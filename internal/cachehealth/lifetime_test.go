package cachehealth

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// comesBack feeds a tracker conversations on model that pause for gap
// between two turns and then read their prompt from cache, or do not:
// enough of them for that pause length to say something.
func comesBack(tracker *Tracker, model string, gap time.Duration, warm bool) {
	for i := 0; i < minGapSamples; i++ {
		id := fmt.Sprintf("%s-%s-%d", model, gap, i)
		read := int64(0)
		if warm {
			read = 20000
		}
		feedAll(tracker,
			claudeTurn(id, "a", model, start, 100, 0, 20000),
			claudeTurn(id, "a", model, start.Add(gap), 20100-read, read, 0),
		)
	}
}

// sentBack reports whether a conversation on model that has been quiet for
// pause is still sent back to the account it was on.
func sentBack(tracker *Tracker, model string, pause time.Duration) bool {
	id := "quiet-" + model
	feedAll(tracker, claudeTurn(id, "a", model, start.Add(3*time.Hour), 100, 0, 20000))
	_, back := tracker.LastCredential(id, start.Add(3*time.Hour+pause))
	return back
}

func TestCacheLifetimeIsLearnedForEachModel(t *testing.T) {
	useLocalKV(t)
	ctx := context.Background()
	tracker := NewTracker()

	// One model drops a prompt within minutes; its sibling on the same
	// provider keeps one for half an hour.
	comesBack(tracker, "fast", 30*time.Second, true)
	comesBack(tracker, "fast", 150*time.Second, false)
	comesBack(tracker, "fast", 8*time.Minute, false)
	comesBack(tracker, "slow", 30*time.Second, true)
	comesBack(tracker, "slow", 8*time.Minute, true)
	comesBack(tracker, "slow", 25*time.Minute, true)

	if sentBack(tracker, "fast", 4*time.Minute) {
		t.Fatal("a conversation quiet past its model's cache lifetime was still sent back")
	}
	// Pauses of two to three minutes were the shortest seen cold, so one
	// inside that range may still be warm and is not given up.
	if !sentBack(tracker, "fast", 170*time.Second) {
		t.Fatal("a conversation was given up inside the shortest pause length seen cold")
	}
	if !sentBack(tracker, "slow", 40*time.Minute) {
		t.Fatal("one model's short lifetime was applied to its sibling")
	}

	// Cold turns at one pause length and warm ones at a longer: the model's
	// conversations do not share a lifetime, and the pauses name none.
	comesBack(tracker, "mixed", 30*time.Second, true)
	comesBack(tracker, "mixed", 8*time.Minute, false)
	comesBack(tracker, "mixed", 25*time.Minute, true)
	if !sentBack(tracker, "mixed", 40*time.Minute) {
		t.Fatal("a lifetime was taken from pauses that disagree")
	}
	// A model never seen warm may only not be reporting its cache reads.
	comesBack(tracker, "silent", 30*time.Second, false)
	comesBack(tracker, "silent", 8*time.Minute, false)
	if !sentBack(tracker, "silent", 40*time.Minute) {
		t.Fatal("a lifetime was taken for a model never seen to read from cache")
	}

	tracker.Flush(ctx)
	restarted := NewTracker()
	restarted.Start(ctx)
	known := map[string]int64{}
	for _, lifetime := range restarted.Report(ctx, start.Add(4*time.Hour), 0, 1).CacheLifetimes {
		if lifetime.Provider != "claude" {
			t.Fatalf("lifetime for an unknown provider: %+v", lifetime)
		}
		if lifetime.Known {
			known[lifetime.Model] = lifetime.Seconds
		}
	}
	if len(known) != 1 || known["fast"] != 180 {
		t.Fatalf("lifetimes known after a restart: %v, want only fast at 180s", known)
	}
}

func TestAConversationGoesByTheLifetimeItsWritesName(t *testing.T) {
	tracker := NewTracker()
	// The model's pauses say ten minutes.
	comesBack(tracker, "claude-opus-5-5", 30*time.Second, true)
	comesBack(tracker, "claude-opus-5-5", 8*time.Minute, false)

	at := start.Add(3 * time.Hour)
	// writes is one turn that wrote fiveMin and hour tokens to cache under
	// those two lifetimes.
	writes := func(id string, at time.Time, fiveMin, hour int64) {
		record := claudeTurn(id, "a", "claude-opus-5-5", at, 100, 0, fiveMin+hour)
		record.Detail.CacheCreation5mTokens, record.Detail.CacheCreation1hTokens = &fiveMin, &hour
		feedAll(tracker, record)
	}
	back := func(id string, pause time.Duration) bool {
		_, ok := tracker.LastCredential(id, at.Add(pause))
		return ok
	}

	writes("hour", at, 0, 20000)
	if !back("hour", 40*time.Minute) {
		t.Fatal("a conversation that writes its cache for an hour was given up after forty minutes")
	}
	if back("hour", 61*time.Minute) {
		t.Fatal("a conversation was sent back after the lifetime its writes name")
	}
	writes("five", at, 20000, 0)
	if back("five", 6*time.Minute) {
		t.Fatal("a conversation that writes its cache for five minutes was sent back after six")
	}
	if !back("five", 4*time.Minute) {
		t.Fatal("a conversation was given up inside the lifetime its writes name")
	}
	// It is as warm as most of its prompt: a long-lived head on a short-lived
	// body is cold once the body is.
	writes("head", at, 16000, 4000)
	if back("head", 6*time.Minute) {
		t.Fatal("a conversation was kept for the lifetime of a small part of its prompt")
	}
	// A compacted conversation starts a new prefix; what it wrote for the
	// old one says nothing about it.
	writes("compacted", at.Add(-time.Minute), 0, 30000)
	writes("compacted", at, 6000, 0)
	if back("compacted", 6*time.Minute) {
		t.Fatal("a compacted conversation was kept for the lifetime of the prompt it dropped")
	}
}

func TestAQuietConversationIsLetGoOnceItsCacheHasLapsed(t *testing.T) {
	tracker := NewTracker()
	comesBack(tracker, "fast", 30*time.Second, true)
	comesBack(tracker, "fast", 150*time.Second, false)
	var dropped []string
	tracker.OnLapse(func(sessionID string) { dropped = append(dropped, sessionID) })

	at := start.Add(3 * time.Hour)
	letGo := func(id string, after time.Duration) bool {
		return slices.Contains(tracker.ReleaseLapsed(at.Add(after)), id)
	}
	feedAll(tracker,
		claudeTurn("known", "a", "fast", at, 100, 0, 20000),
		claudeTurn("unknown", "a", "slow", at, 100, 0, 20000),
	)
	if live, _ := tracker.Conversation("known"); live.CacheSeconds != 180 {
		t.Fatalf("cache lifetime shown for the conversation: %ds, want 180", live.CacheSeconds)
	}

	if letGo("known", 2*time.Minute) {
		t.Fatal("a conversation was let go while its cache could still be warm")
	}
	if !letGo("known", 4*time.Minute) {
		t.Fatal("a conversation quiet past its cache lifetime was kept on its account")
	}
	if !slices.Contains(dropped, "known") {
		t.Fatal("its binding was not dropped")
	}
	if letGo("known", 5*time.Minute) {
		t.Fatal("a conversation was let go twice in one pause")
	}
	// It comes back, and goes quiet again.
	feedAll(tracker, claudeTurn("known", "a", "fast", at.Add(6*time.Minute), 100, 0, 20000))
	if letGo("known", 7*time.Minute) || !letGo("known", 10*time.Minute) {
		t.Fatal("a conversation that came back was not let go again after its next pause")
	}
	// Where no lifetime is known, the session affinity setting decides.
	if letGo("unknown", 30*time.Minute) || letGo("unknown", 3*time.Hour) || slices.Contains(dropped, "unknown") {
		t.Fatal("a conversation whose cache lifetime nobody knows was let go")
	}
}
