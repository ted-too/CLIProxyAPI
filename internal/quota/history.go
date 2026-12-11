package quota

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// History is how each window's usage moved over time. A point is written
// only when a reading differs from the last one, so an idle account costs
// nothing and a busy one costs a point per read. Like the rest of the
// package's state it lives in the proxy's KV store, one value per UTC day,
// and expires with the store's native TTL.
const (
	keyHistoryPrefix = "quota:v1:history:"
	// historyTTL is how long a day of history is kept.
	historyTTL = 35 * 24 * time.Hour
	// MaxHistoryDays is the longest span a history report covers.
	MaxHistoryDays = 35
	// historyFlushInterval is how often changed days are written.
	historyFlushInterval = 15 * time.Minute
	// historyDaysInMemory is how many recent days are held after a flush.
	historyDaysInMemory = 2
)

// HistoryPoint is one usage reading of one window.
type HistoryPoint struct {
	// T is the reading's time in Unix seconds.
	T int64 `json:"t"`
	// Used is the window's used percent, 0-100.
	Used float64 `json:"u"`
	// Reset is when the window resets, in Unix seconds; 0 while unknown.
	Reset int64 `json:"r,omitempty"`
}

// dayHistory is one UTC day: credential ID, then window ID, then readings.
type dayHistory map[string]map[string][]HistoryPoint

// WindowHistory is one window's readings with the window's current details.
type WindowHistory struct {
	ID           string         `json:"id"`
	Kind         string         `json:"kind,omitempty"`
	Label        string         `json:"label,omitempty"`
	Models       []string       `json:"models,omitempty"`
	ExceptModels []string       `json:"except_models,omitempty"`
	Points       []HistoryPoint `json:"points"`
	// Ended lists the periods of a long window that finished inside the
	// report: the score routing is kept by.
	Ended []PeriodEnd `json:"ended,omitempty"`
}

// PeriodEnd is one finished period of a window: when it reset, and how much
// of it had been used when it was last read before that. The rest was lost.
// The last read can be some time before the reset, so Used is a floor.
type PeriodEnd struct {
	// T is the reset time in Unix seconds.
	T int64 `json:"t"`
	// Used is the used percent last seen, 0-100.
	Used float64 `json:"u"`
}

// periodEnds finds the finished periods in a window's readings, oldest first.
func periodEnds(points []HistoryPoint) []PeriodEnd {
	var out []PeriodEnd
	for i := 1; i < len(points); i++ {
		last, next := points[i-1], points[i]
		// Still inside the period the earlier reading belongs to.
		if last.Reset == 0 || last.Reset > next.T {
			continue
		}
		if next.Reset != 0 && math.Abs(float64(next.Reset-last.Reset)) <= samePeriodSlack.Seconds() {
			continue
		}
		out = append(out, PeriodEnd{T: last.Reset, Used: last.Used})
	}
	return out
}

// AccountHistory is one credential's windows.
type AccountHistory struct {
	AuthIndex string          `json:"auth_index"`
	Provider  string          `json:"provider"`
	Label     string          `json:"label"`
	Windows   []WindowHistory `json:"windows"`
}

// HistoryReport is the usage history served by the management API.
type HistoryReport struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Persisted is false when the KV store is off and history is memory-only.
	Persisted bool             `json:"persisted"`
	Accounts  []AccountHistory `json:"accounts"`
}

func historyDate(at time.Time) string { return at.UTC().Format("2006-01-02") }

// recordLocked appends a point for every window whose reading changed.
// Callers hold t.mu for writing.
func (t *Tracker) recordLocked(snapshot Snapshot) {
	if snapshot.AuthID == "" || snapshot.UsageAt.IsZero() {
		return
	}
	t.creditLocked(snapshot)
	at := snapshot.UsageAt.UTC()
	date := historyDate(at)
	for _, w := range snapshot.Windows {
		if w.ID == "" {
			continue
		}
		point := HistoryPoint{T: at.Unix(), Used: math.Round(w.UsedPercent*100) / 100}
		if w.ResetsAt != nil {
			point.Reset = w.ResetsAt.Truncate(time.Minute).Unix()
		}
		key := snapshot.AuthID + "|" + w.ID
		if last, ok := t.historyLast[key]; ok {
			// An unused window that has not started reports a moving reset
			// time; that is not a change worth a point.
			idle := point.Used == 0 && last.Used == 0
			if point.T <= last.T || (point.Used == last.Used && (idle || point.Reset == last.Reset)) {
				continue
			}
		}
		t.historyLast[key] = point
		day := t.history[date]
		if day == nil {
			day = make(dayHistory)
			t.history[date] = day
		}
		windows := day[snapshot.AuthID]
		if windows == nil {
			windows = make(map[string][]HistoryPoint)
			day[snapshot.AuthID] = windows
		}
		windows[w.ID] = append(windows[w.ID], point)
		t.historyDirty[date] = true
	}
}

// HandleUsage implements usage.Plugin. A finished request is the third thing
// that asks for fresh data, after routing a new session and a report: it
// captures usage the provider reported on the response and re-reads the
// credential when its last read is old enough. Reads therefore follow
// traffic, and an idle proxy still makes none.
func (t *Tracker) HandleUsage(_ context.Context, record usage.Record) {
	if t == nil || strings.TrimSpace(record.AuthID) == "" {
		return
	}
	t.mu.RLock()
	creds := t.creds
	t.mu.RUnlock()
	if creds == nil {
		return
	}
	var auth *coreauth.Auth
	if lookup, ok := creds.(interface {
		GetByID(id string) (*coreauth.Auth, bool)
	}); ok {
		auth, _ = lookup.GetByID(record.AuthID)
	} else {
		for _, candidate := range creds.List() {
			if candidate != nil && candidate.ID == record.AuthID {
				auth = candidate
				break
			}
		}
	}
	if auth == nil {
		return
	}
	if !record.Failed {
		t.mu.Lock()
		t.countTokensLocked(auth.ID, record)
		t.mu.Unlock()
	}
	t.notePeers(creds.List())
	t.noteWork(auth, record)
	t.view(auth, auth.ID, t.now())
	if !record.Failed {
		t.moveIfHeld(auth, record)
	}
	t.refreshIfDue(auth)
}

// startHistory restores recent history and writes changes back every
// historyFlushInterval until ctx ends.
func (t *Tracker) startHistory(ctx context.Context) {
	now := t.now()
	var dates []string
	for i := historyDaysInMemory - 1; i >= 0; i-- {
		dates = append(dates, historyDate(now.AddDate(0, 0, -i)))
	}
	loaded := make(map[string]dayHistory)
	loadHistoryDays(ctx, dates, loaded)
	t.mu.Lock()
	for date, day := range loaded {
		if _, held := t.history[date]; held {
			continue
		}
		t.history[date] = day
	}
	// Seed the last readings so a restart does not repeat them.
	for _, date := range dates {
		for authID, windows := range t.history[date] {
			for windowID, points := range windows {
				if len(points) > 0 {
					key := authID + "|" + windowID
					if last, ok := t.historyLast[key]; !ok || points[len(points)-1].T > last.T {
						t.historyLast[key] = points[len(points)-1]
					}
				}
			}
		}
	}
	t.mu.Unlock()
	go func() {
		ticker := time.NewTicker(historyFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				t.flushHistory(ctx)
			}
		}
	}()
}

// flushHistory writes changed days to the KV store and drops stored days
// that are no longer current from memory.
func (t *Tracker) flushHistory(ctx context.Context) bool {
	t.mu.Lock()
	days := make(map[string]dayHistory, len(t.historyDirty))
	for date := range t.historyDirty {
		days[date] = copyDay(t.history[date])
	}
	t.mu.Unlock()
	if len(days) == 0 {
		_, kvMode, _ := kvstore.CurrentKVClient()
		return kvMode
	}
	stored := true
	for date, day := range days {
		if !kvstore.KVSetJSONBestEffort(ctx, keyHistoryPrefix+date, day, historyTTL) {
			stored = false
		}
	}
	if !stored {
		// Nothing was lost: the days stay in memory and stay marked changed.
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for date, written := range days {
		// A point added while writing keeps the day marked changed.
		if countPoints(t.history[date]) == countPoints(written) {
			delete(t.historyDirty, date)
		}
	}
	oldest := historyDate(t.now().AddDate(0, 0, -(historyDaysInMemory - 1)))
	for date := range t.history {
		if date < oldest && !t.historyDirty[date] {
			delete(t.history, date)
		}
	}
	return true
}

func copyDay(day dayHistory) dayHistory {
	out := make(dayHistory, len(day))
	for authID, windows := range day {
		copied := make(map[string][]HistoryPoint, len(windows))
		for windowID, points := range windows {
			copied[windowID] = append([]HistoryPoint(nil), points...)
		}
		out[authID] = copied
	}
	return out
}

func countPoints(day dayHistory) int {
	total := 0
	for _, windows := range day {
		for _, points := range windows {
			total += len(points)
		}
	}
	return total
}

// loadHistoryDays reads the given days from the KV store into out, skipping
// days already present. It reports whether a store was available.
func loadHistoryDays(ctx context.Context, dates []string, out map[string]dayHistory) bool {
	_, kvMode, errClient := kvstore.CurrentKVClient()
	if !kvMode || errClient != nil {
		return false
	}
	for _, date := range dates {
		if _, ok := out[date]; ok {
			continue
		}
		var day dayHistory
		if _, found := kvstore.KVGetJSONBestEffort(ctx, keyHistoryPrefix+date, &day); found && len(day) > 0 {
			out[date] = day
		}
	}
	return true
}

// History returns every credential's readings over the last days days. It
// makes no upstream call.
func (t *Tracker) History(ctx context.Context, days int, now time.Time) HistoryReport {
	if days < 1 {
		days = 1
	}
	if days > MaxHistoryDays {
		days = MaxHistoryDays
	}
	from := now.UTC().AddDate(0, 0, -(days - 1)).Truncate(24 * time.Hour)
	var dates []string
	for i := days - 1; i >= 0; i-- {
		dates = append(dates, historyDate(now.AddDate(0, 0, -i)))
	}
	loaded := make(map[string]dayHistory, len(dates))
	t.mu.RLock()
	for _, date := range dates {
		if day, ok := t.history[date]; ok {
			loaded[date] = copyDay(day)
		}
	}
	snapshots := make(map[string]Snapshot, len(t.snapshots))
	for id, snapshot := range t.snapshots {
		snapshots[id] = snapshot
	}
	t.mu.RUnlock()
	report := HistoryReport{From: from, To: now.UTC(), Accounts: []AccountHistory{}}
	report.Persisted = loadHistoryDays(ctx, dates, loaded)

	series := make(map[string]map[string][]HistoryPoint)
	for _, date := range dates {
		for authID, windows := range loaded[date] {
			if series[authID] == nil {
				series[authID] = make(map[string][]HistoryPoint)
			}
			for windowID, points := range windows {
				series[authID][windowID] = append(series[authID][windowID], points...)
			}
		}
	}
	for authID, windows := range series {
		// History of a credential that has since been removed is not served.
		snapshot, ok := snapshots[authID]
		if !ok {
			continue
		}
		account := AccountHistory{AuthIndex: snapshot.AuthIndex, Provider: snapshot.Provider, Label: snapshot.Label}
		for windowID, points := range windows {
			sort.SliceStable(points, func(i, j int) bool { return points[i].T < points[j].T })
			entry := WindowHistory{ID: windowID, Points: points}
			if w, okWindow := snapshot.window(windowID); okWindow {
				entry.Kind, entry.Label, entry.Models, entry.ExceptModels = w.Kind, w.Label, w.Models, w.ExceptModels
			}
			if entry.Kind != KindSession {
				entry.Ended = periodEnds(points)
			}
			account.Windows = append(account.Windows, entry)
		}
		sort.Slice(account.Windows, func(i, j int) bool { return account.Windows[i].ID < account.Windows[j].ID })
		report.Accounts = append(report.Accounts, account)
	}
	sort.Slice(report.Accounts, func(i, j int) bool {
		a, b := report.Accounts[i], report.Accounts[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		return a.AuthIndex < b.AuthIndex
	})
	return report
}

var _ usage.Plugin = (*Tracker)(nil)
