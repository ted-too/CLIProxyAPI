package prices

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// listFixture is LiteLLM's price list cut down to the shapes that matter.
const listFixture = `{
  "sample_spec": {"input_cost_per_token": "a number", "output_cost_per_token": "a number"},
  "claude-opus-5-5": {"input_cost_per_token": 4e-06, "output_cost_per_token": 2e-05,
    "cache_read_input_token_cost": 2e-07, "cache_creation_input_token_cost": 5e-06,
    "cache_creation_input_token_cost_above_1hr": 8e-06, "input_cost_per_token_batches": 2e-06},
  "vertex_ai/claude-opus-5-5": {"input_cost_per_token": 9e-06, "output_cost_per_token": 9e-05},
  "perplexity/google/gemini-4-neon": {"input_cost_per_token": 7e-06, "output_cost_per_token": 7e-05},
  "gemini/gemini-4-neon": {"input_cost_per_token": 3e-06, "output_cost_per_token": 1.5e-05, "cache_read_input_token_cost": 1.5e-07},
  "azure/resold-model": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06},
  "github_copilot/resold-model": {"input_cost_per_token": 5e-06, "output_cost_per_token": 6e-06},
  "embedding-only": {"input_cost_per_token": 1e-07}
}`

func TestTheBookPricesModelsFromThePublishedList(t *testing.T) {
	var reads atomic.Int64
	list := atomic.Value{}
	list.Store(listFixture)
	status := atomic.Int64{}
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		w.WriteHeader(int(status.Load()))
		_, _ = io.WriteString(w, list.Load().(string))
	}))
	defer server.Close()

	book := NewBook(server.URL, nil)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	book.now = func() time.Time { return now }
	ctx := context.Background()

	// With no list held, the first ask reads one and waits for it.
	table := book.Table(ctx, nil)
	if reads.Load() != 1 || !table.FetchedAt.Equal(now) || table.Error != "" {
		t.Fatalf("first ask: reads=%d table=%+v", reads.Load(), table)
	}
	opus, ok := table.Rates("claude-opus-5-5")
	if want := (Rates{Input: 4e-06, Output: 2e-05, CacheRead: 2e-07, CacheWrite: 5e-06, CacheWriteLong: 8e-06}); !ok || opus != want {
		t.Fatalf("a model under its own name: %+v %v", opus, ok)
	}
	// A model listed only under sellers takes its maker's price. One with
	// no cache prices pays the input price to write, and the same for a
	// long write as a short one.
	neon, ok := table.Rates("gemini-4-neon")
	if want := (Rates{Input: 3e-06, Output: 1.5e-05, CacheRead: 1.5e-07, CacheWrite: 3e-06, CacheWriteLong: 3e-06}); !ok || neon != want {
		t.Fatalf("a model under its maker's prefix: %+v %v", neon, ok)
	}
	// The hub's names carry a reasoning level or a context variant the
	// list does not.
	for _, name := range []string{"gemini-4-neon-high", "Claude-Opus-5-5[1m]", "claude-opus-5-5(high)"} {
		if _, ok := table.Rates(name); !ok {
			t.Fatalf("%s was not priced", name)
		}
	}
	// Not priced: resellers who disagree with no maker to settle it, an
	// entry with no output price, a different model that only shares a
	// stem, and one the list does not have.
	for _, name := range []string{"resold-model", "embedding-only", "claude-opus-5", "gpt-7"} {
		if rates, ok := table.Rates(name); ok {
			t.Fatalf("%s was priced: %+v", name, rates)
		}
	}

	// A held list is not read again within the day.
	now = now.Add(23 * time.Hour)
	book.Table(ctx, []string{"claude-opus-5-5"})
	if reads.Load() != 1 {
		t.Fatalf("a fresh list was read again: reads=%d", reads.Load())
	}

	// A model the list does not name is worth one more read, in case the
	// list was read before the model came out. The answer does not wait.
	list.Store(`{"gpt-7": {"input_cost_per_token": 1e-05, "output_cost_per_token": 5e-05}}`)
	if _, ok := book.Table(ctx, []string{"gpt-7"}).Rates("gpt-7"); ok {
		t.Fatal("the ask waited for the new list")
	}
	waitFor(t, func() bool { _, ok := book.Table(ctx, nil).Rates("gpt-7"); return ok })
	if reads.Load() != 2 {
		t.Fatalf("reads=%d", reads.Load())
	}
	// Still unlisted after that read: it is not asked about again.
	now = now.Add(time.Hour)
	book.Table(ctx, []string{"never-listed"})
	waitFor(t, func() bool { return reads.Load() == 3 })
	now = now.Add(time.Hour)
	book.Table(ctx, []string{"never-listed"})
	time.Sleep(50 * time.Millisecond)
	if reads.Load() != 3 {
		t.Fatalf("an unlisted model was asked about twice: reads=%d", reads.Load())
	}

	// A day on the list is read again. A read that fails keeps the prices
	// already held and says why.
	status.Store(http.StatusInternalServerError)
	now = now.Add(25 * time.Hour)
	book.Table(ctx, nil)
	waitFor(t, func() bool { return book.Table(ctx, nil).Error != "" })
	if _, ok := book.Table(ctx, nil).Rates("gpt-7"); !ok {
		t.Fatal("a failed read dropped the prices held")
	}
}

func TestTheOwnerCanPriceAModelThemselves(t *testing.T) {
	var reads atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		_, _ = io.WriteString(w, listFixture)
	}))
	defer server.Close()
	book := NewBook(server.URL, nil)
	ctx := context.Background()
	book.Table(ctx, nil)

	mine := Rates{Input: 1e-06, Output: 2e-06, CacheRead: 1e-07, CacheWrite: 1e-06, CacheWriteLong: 1e-06}
	if errSet := book.SetOwn(ctx, " GPT-7[1m] ", &mine); errSet != nil {
		t.Fatal(errSet)
	}
	// The price holds for the model under any context variant or reasoning
	// level, and the table says it is the owner's. The list is not read
	// again for a model the owner priced.
	table := book.Table(ctx, []string{"gpt-7-high"})
	for _, name := range []string{"gpt-7", "gpt-7-high", "GPT-7(low)"} {
		if rates, own := table.Own(name); !own || rates != mine {
			t.Fatalf("%s: %+v %v", name, rates, own)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if reads.Load() != 1 {
		t.Fatalf("the list was read for a model the owner priced: reads=%d", reads.Load())
	}
	// It comes before the list's price for a model the list has, and a
	// model the owner did not price keeps the list's.
	if errSet := book.SetOwn(ctx, "claude-opus-5-5", &mine); errSet != nil {
		t.Fatal(errSet)
	}
	table = book.Table(ctx, nil)
	if rates, _ := table.Rates("claude-opus-5-5"); rates != mine {
		t.Fatalf("the owner's price did not come first: %+v", rates)
	}
	if rates, own := table.Own("gemini-4-neon"); own || rates.Input != 3e-06 {
		t.Fatalf("a model the owner did not price: %+v %v", rates, own)
	}
	if held := book.Own(ctx); len(held) != 2 || held["gpt-7"] != mine {
		t.Fatalf("held %+v", held)
	}

	// Taking a price away gives the model back to the list.
	if errSet := book.SetOwn(ctx, "claude-opus-5-5", nil); errSet != nil {
		t.Fatal(errSet)
	}
	if rates, own := book.Table(ctx, nil).Own("claude-opus-5-5"); own || rates.Input != 4e-06 {
		t.Fatalf("after clearing: %+v %v", rates, own)
	}
	if errSet := book.SetOwn(ctx, "gpt-7", nil); errSet != nil {
		t.Fatal(errSet)
	}
	if _, ok := book.Table(ctx, nil).Rates("gpt-7"); ok {
		t.Fatal("a cleared price still priced the model")
	}

	// No model, a negative price and an absurd one are refused.
	if errSet := book.SetOwn(ctx, "  ", &mine); errSet == nil {
		t.Fatal("a price for no model was taken")
	}
	for _, bad := range []Rates{{Input: -1e-06}, {Output: 2}} {
		if errSet := book.SetOwn(ctx, "gpt-7", &bad); errSet == nil {
			t.Fatalf("%+v was taken", bad)
		}
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
