// Package prices holds what each model costs at its maker's list price, so
// that what the hub served on subscriptions can be valued.
//
// The prices are LiteLLM's published list. Nothing is fetched until
// somebody asks for a price: the list is then read at most once a day, and
// once more when a model turns up that it does not name. The owner can give
// a model a price of their own, which is used before the list's.
package prices

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/httpfetch"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	log "github.com/sirupsen/logrus"
)

const (
	// ListURL is LiteLLM's price list.
	ListURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	// SourceName names the list in reports.
	SourceName = "litellm"

	keyTable = "prices:v1:table"
	// listAge is how old a held list may get before it is read again.
	listAge = 24 * time.Hour
	// retryGap is the shortest time between two reads, whatever asks.
	retryGap = 10 * time.Minute
	// maxListBytes bounds the download; the list is about 6 MB.
	maxListBytes  = 32 << 20
	fetchDeadline = 30 * time.Second
)

// Rates are one model's list prices in US dollars per token.
type Rates struct {
	Input     float64 `json:"in"`
	Output    float64 `json:"out"`
	CacheRead float64 `json:"read"`
	// CacheWrite is the price of a cache write kept under an hour, and
	// CacheWriteLong of one kept an hour or longer.
	CacheWrite     float64 `json:"write"`
	CacheWriteLong float64 `json:"write_long"`
}

// Table is a price list as it was at one read.
type Table struct {
	// FetchedAt is when the list was read; zero when there is none.
	FetchedAt time.Time
	// Error is why the latest read failed, when it did. The table then
	// still holds the list from the read before.
	Error string
	rates map[string]Rates
	// own are the owner's prices, used before the list's.
	own map[string]Rates
}

// NewTable returns a price list of rates by bare, lower-case model name, as
// Parse gives them, read at fetchedAt.
func NewTable(rates map[string]Rates, fetchedAt time.Time) Table {
	return Table{FetchedAt: fetchedAt, rates: rates}
}

// WithOwn returns the list with the owner's prices, by nameKey, put before
// its own.
func (t Table) WithOwn(own map[string]Rates) Table {
	t.own = own
	return t
}

// Rates returns a model's prices: the owner's when they gave one, else the
// list's. A model not named under the name the hub uses is looked up without
// the reasoning level or the context variant on the end of that name.
func (t Table) Rates(model string) (Rates, bool) {
	rates, _, found := t.lookup(model)
	return rates, found
}

// Own returns the owner's prices for a model, when those are the ones it is
// priced at.
func (t Table) Own(model string) (Rates, bool) {
	rates, own, _ := t.lookup(model)
	return rates, own
}

func (t Table) lookup(model string) (rates Rates, own, found bool) {
	key := nameKey(model)
	for key != "" {
		if rates, ok := t.own[key]; ok {
			return rates, true, true
		}
		if rates, ok := t.rates[key]; ok {
			return rates, false, true
		}
		cut := strings.LastIndex(key, "-")
		if cut < 0 || !reasoningLevels[key[cut+1:]] {
			break
		}
		key = key[:cut]
	}
	return Rates{}, false, false
}

// nameKey is the name a model's prices are kept under: lower-case, without
// the context variant in brackets on its end.
func nameKey(model string) string {
	key := strings.ToLower(strings.TrimSpace(model))
	for _, open := range []string{"[", "("} {
		if cut := strings.Index(key, open); cut > 0 {
			key = key[:cut]
		}
	}
	return strings.TrimSpace(key)
}

// reasoningLevels are the words a provider puts on the end of a model's
// name to pick how hard it thinks. They do not change its price.
var reasoningLevels = map[string]bool{
	"minimal": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true, "thinking": true,
}

// Book keeps the price list current.
type Book struct {
	mu       sync.Mutex
	url      string
	client   httpfetch.Doer
	now      func() time.Time
	table    Table
	restored bool
	triedAt  time.Time
	fetching chan struct{}
	// asked are the unlisted models a read has already been made for.
	asked map[string]bool
	// own are the owner's prices by nameKey.
	own map[string]Rates
}

// NewBook returns a book that reads the list at url with client; an empty
// url is ListURL and a nil client the default one.
func NewBook(url string, client httpfetch.Doer) *Book {
	if strings.TrimSpace(url) == "" {
		url = ListURL
	}
	return &Book{url: url, client: client, now: time.Now, asked: make(map[string]bool), own: make(map[string]Rates)}
}

var defaultBook = NewBook("", nil)

// Default returns the process-wide book.
func Default() *Book { return defaultBook }

// Table returns the price list for pricing models.
//
// With no list held it reads one and waits for it. A held list older than a
// day is read again in the background, and so is one that does not name one
// of models, once for each such model: a list read before a model came out
// would otherwise leave it unpriced for a day.
func (b *Book) Table(ctx context.Context, models []string) Table {
	b.mu.Lock()
	b.restoreLocked(ctx)
	now := b.now()
	held := len(b.table.rates) > 0
	due := !held || now.Sub(b.table.FetchedAt) >= listAge
	for _, model := range models {
		// A model the owner priced needs nothing from the list.
		if _, listed := b.table.WithOwn(b.own).Rates(model); held && !listed && !b.asked[model] {
			b.asked[model] = true
			due = true
		}
	}
	var wait chan struct{}
	if due && b.fetching == nil && (b.triedAt.IsZero() || now.Sub(b.triedAt) >= retryGap) {
		b.triedAt = now
		b.fetching = make(chan struct{})
		go b.fetch(b.fetching)
	}
	if !held {
		wait = b.fetching
	}
	b.mu.Unlock()

	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	own := make(map[string]Rates, len(b.own))
	for name, rates := range b.own {
		own[name] = rates
	}
	return b.table.WithOwn(own)
}

// restoreLocked loads the held list and the owner's prices from the KV
// store, once.
func (b *Book) restoreLocked(ctx context.Context) {
	if b.restored {
		return
	}
	b.restored = true
	var stored struct {
		FetchedAt time.Time        `json:"fetched_at"`
		Rates     map[string]Rates `json:"rates"`
	}
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyTable, &stored); found && len(stored.Rates) > 0 {
		b.table = NewTable(stored.Rates, stored.FetchedAt)
	}
	var own map[string]Rates
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyOwn, &own); found {
		for name, rates := range own {
			if _, held := b.own[name]; !held && rates.valid() {
				b.own[name] = rates
			}
		}
	}
}

// fetch reads the list and keeps it. It outlives the request that began
// it, so the list is still stored when that request is abandoned.
func (b *Book) fetch(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), fetchDeadline)
	defer cancel()
	var rates map[string]Rates
	data, errFetch := httpfetch.GetBytes(ctx, b.client, b.url, map[string]string{"Accept": "application/json"}, maxListBytes)
	if errFetch == nil {
		rates, errFetch = Parse(data)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	defer close(done)
	b.fetching = nil
	if errFetch != nil {
		log.Warnf("prices: the price list could not be read: %v", errFetch)
		b.table.Error = errFetch.Error()
		return
	}
	b.table = NewTable(rates, b.now().UTC())
	kvstore.KVSetJSONBestEffort(ctx, keyTable, map[string]any{"fetched_at": b.table.FetchedAt, "rates": rates}, 0)
}

// makers are LiteLLM's prefixes for the model makers' own APIs. A model
// listed only under prefixes takes the maker's price before a reseller's.
var makers = map[string]bool{
	"anthropic": true, "openai": true, "gemini": true, "xai": true, "deepseek": true, "mistral": true, "meta": true,
}

// Parse reads a LiteLLM price list into prices by bare model name.
//
// An entry needs an input and an output price. A cache read or write with
// no price of its own costs what input does, and a long cache write what a
// short one does. The list's batch, priority and large-prompt prices are
// left out: the tallies priced with this do not say which requests those
// applied to.
func Parse(data []byte) (map[string]Rates, error) {
	var doc map[string]json.RawMessage
	if errDecode := json.Unmarshal(data, &doc); errDecode != nil {
		return nil, errDecode
	}
	rates := make(map[string]Rates, len(doc))
	type candidate struct {
		rates    Rates
		maker    bool
		disputed bool
	}
	prefixed := make(map[string]*candidate)
	for name, raw := range doc {
		var entry struct {
			Input      *float64 `json:"input_cost_per_token"`
			Output     *float64 `json:"output_cost_per_token"`
			CacheRead  *float64 `json:"cache_read_input_token_cost"`
			CacheWrite *float64 `json:"cache_creation_input_token_cost"`
			WriteLong  *float64 `json:"cache_creation_input_token_cost_above_1hr"`
		}
		if errEntry := json.Unmarshal(raw, &entry); errEntry != nil || entry.Input == nil || entry.Output == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		one := Rates{Input: *entry.Input, Output: *entry.Output, CacheRead: *entry.Input, CacheWrite: *entry.Input}
		if entry.CacheRead != nil {
			one.CacheRead = *entry.CacheRead
		}
		if entry.CacheWrite != nil {
			one.CacheWrite = *entry.CacheWrite
		}
		one.CacheWriteLong = one.CacheWrite
		if entry.WriteLong != nil {
			one.CacheWriteLong = *entry.WriteLong
		}
		slash := strings.LastIndex(key, "/")
		if slash < 0 {
			rates[key] = one
			continue
		}
		bare, maker := key[slash+1:], makers[key[:strings.Index(key, "/")]]
		held := prefixed[bare]
		switch {
		case bare == "":
		case held == nil || (maker && !held.maker):
			prefixed[bare] = &candidate{rates: one, maker: maker}
		case maker == held.maker && held.rates != one:
			// Two sellers of the same standing disagree: neither is taken.
			held.disputed = true
		}
	}
	for bare, held := range prefixed {
		if _, listed := rates[bare]; !listed && !held.disputed {
			rates[bare] = held.rates
		}
	}
	return rates, nil
}
