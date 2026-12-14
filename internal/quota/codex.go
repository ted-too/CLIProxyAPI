package quota

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// CodexSource reads the ChatGPT subscription limits Codex draws on.
//
// ChatGPT reports a rate limit as up to two windows, in a "primary" and a
// "secondary" slot, each with its own length. Which limit sits in which slot
// depends on the plan: one with a weekly limit alone reports it in the slot
// where another plan reports its 5-hour one. So nothing here goes by the
// slot or assumes a length. A window's ID, kind and label all come from the
// length the account reports, and a limit keeps its history, pace and
// reserve when the plan changes around it.
type CodexSource struct {
	// BaseURL overrides the ChatGPT origin (tests).
	BaseURL string
}

// Provider implements Source.
func (CodexSource) Provider() string { return "codex" }

// codexSlots are the two places ChatGPT reports a window of a rate limit.
var codexSlots = []string{"primary", "secondary"}

// codexResetCredits is the one kind of banked reset ChatGPT reports.
const codexResetCredits = "rate_limit_reset_credits"

// Fetch implements Source.
func (s CodexSource) Fetch(ctx context.Context, client Client, auth *coreauth.Auth, _ *config.Config) ([]Window, []BankedReset, string, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		base = "https://chatgpt.com"
	}
	headers := http.Header{}
	headers.Set("Accept", "application/json")
	data, errFetch := fetchJSON(ctx, client, auth, http.MethodGet, base+"/backend-api/wham/usage", nil, headers)
	if errFetch != nil {
		return nil, nil, "", errFetch
	}
	windows, resets, plan := parseCodexUsage(data, time.Now())
	return windows, resets, plan, nil
}

func parseCodexUsage(data []byte, now time.Time) ([]Window, []BankedReset, string) {
	doc := ojson.NewDoc(data)
	windows := codexRateLimit(doc.Get("rate_limit"), "", "", now)
	var cleared []string
	for _, w := range windows {
		cleared = append(cleared, w.ID)
	}
	// A limit of its own for one model or feature, beside the account's.
	doc.Get("additional_rate_limits").ForEach(func(_, extra ojson.Result) bool {
		name := strings.TrimSpace(extra.Get("limit_name").String())
		if name == "" {
			return true
		}
		windows = append(windows, codexRateLimit(extra.Get("rate_limit"), strings.ToLower(name)+":", name, now)...)
		return true
	})

	var resets []BankedReset
	credits := doc.Get(codexResetCredits)
	if count := int(credits.Get("available_count").Int()); count > 0 && len(cleared) > 0 {
		// ChatGPT gives a count and how many of them apply right now, and
		// no expiry. It is taken to clear the account's own limit.
		resets = append(resets, BankedReset{
			ID: codexResetCredits, Label: "Limit reset", Count: count, Clears: cleared,
			Usable: credits.Get("applicable_available_count").Int() > 0,
		})
	}
	return windows, resets, strings.TrimSpace(doc.Get("plan_type").String())
}

// codexRateLimit reads the windows of one rate limit. prefix and name are
// set for a limit that covers one model: they scope its window IDs and
// labels, and the window then only counts for models named like it.
func codexRateLimit(limit ojson.Result, prefix, name string, now time.Time) []Window {
	var windows []Window
	for _, slot := range codexSlots {
		node := limit.Get(slot + "_window")
		length := time.Duration(node.Get("limit_window_seconds").Int()) * time.Second
		if !node.IsObject() || length <= 0 {
			continue
		}
		w := codexWindow(prefix, name, length, node.Get("used_percent").Float())
		switch {
		case node.Get("reset_at").Int() > 0:
			resets := time.Unix(node.Get("reset_at").Int(), 0).UTC()
			w.ResetsAt = &resets
		case node.Get("reset_after_seconds").Exists():
			resets := now.Add(time.Duration(node.Get("reset_after_seconds").Int()) * time.Second).UTC()
			w.ResetsAt = &resets
		}
		windows = append(windows, w)
	}
	return windows
}

// codexWindow describes a window by its length: under a day it is a session
// limit, from a day up a long one. The ID is the length too ("5h", "7d"), so
// the same limit is the same window in whichever slot it is reported.
func codexWindow(prefix, name string, length time.Duration, used float64) Window {
	w := Window{Kind: KindWeekly, UsedPercent: clampPercent(used)}
	if length < 24*time.Hour {
		w.Kind = KindSession
	}
	switch {
	case length >= 24*time.Hour && length%(24*time.Hour) == 0:
		days := int(length / (24 * time.Hour))
		w.ID, w.Label = fmt.Sprintf("%dd", days), fmt.Sprintf("%d-day limit", days)
		if days == 7 {
			w.Label = "Weekly limit"
		}
	case length >= time.Hour && length%time.Hour == 0:
		hours := int(length / time.Hour)
		w.ID, w.Label = fmt.Sprintf("%dh", hours), fmt.Sprintf("%d-hour limit", hours)
	default:
		minutes := int(length / time.Minute)
		w.ID, w.Label = fmt.Sprintf("%dm", minutes), fmt.Sprintf("%d-minute limit", minutes)
	}
	w.ID = prefix + w.ID
	if name != "" {
		w.Label = name + " " + strings.ToLower(w.Label[:1]) + w.Label[1:]
		w.Models = []string{strings.ToLower(name)}
	}
	return w
}

// Observe implements LiveObserver from the X-Codex headers ChatGPT sends on
// every response, and the same figures it sends as an event on a websocket.
func (CodexSource) Observe(auth *coreauth.Auth) ([]Window, time.Time) {
	if auth == nil || len(auth.Quota.Signals) == 0 || auth.Quota.ObservedAt.IsZero() {
		return nil, time.Time{}
	}
	observed := auth.Quota.ObservedAt.UTC()
	signals := make(map[string]string, len(auth.Quota.Signals))
	for key, value := range auth.Quota.Signals {
		signals[strings.ToLower(key)] = strings.TrimSpace(value)
	}
	var windows []Window
	for _, slot := range codexSlots {
		prefix := "x-codex-" + slot + "-"
		used, errUsed := strconv.ParseFloat(signals[prefix+"used-percent"], 64)
		minutes, errMinutes := strconv.ParseInt(signals[prefix+"window-minutes"], 10, 64)
		if errUsed != nil || errMinutes != nil || minutes <= 0 {
			continue
		}
		w := codexWindow("", "", time.Duration(minutes)*time.Minute, used)
		if epoch, errEpoch := strconv.ParseInt(signals[prefix+"reset-at"], 10, 64); errEpoch == nil && epoch > 0 {
			resets := time.Unix(epoch, 0).UTC()
			w.ResetsAt = &resets
		} else if after, errAfter := strconv.ParseInt(signals[prefix+"reset-after-seconds"], 10, 64); errAfter == nil && after >= 0 {
			resets := observed.Add(time.Duration(after) * time.Second)
			w.ResetsAt = &resets
		}
		windows = append(windows, w)
	}
	return windows, observed
}

// codexNewestClient is the client version the model list is asked for as.
// ChatGPT lists only the models the asking Codex version can use, and the
// proxy stands in for whichever client calls it, so it asks as one newer
// than any: the answer is then everything the account has.
const codexNewestClient = "999.0.0"

// Models implements ModelLister with ChatGPT's Codex model list, which
// answers for the account the token belongs to.
func (s CodexSource) Models(ctx context.Context, client Client, auth *coreauth.Auth, _ *config.Config) ([]Model, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		base = "https://chatgpt.com"
	}
	headers := http.Header{}
	headers.Set("Accept", "application/json")
	data, errFetch := fetchJSON(ctx, client, auth, http.MethodGet, base+"/backend-api/codex/models?client_version="+codexNewestClient, nil, headers)
	if errFetch != nil {
		return nil, errFetch
	}
	return parseCodexModels(data), nil
}

func parseCodexModels(data []byte) []Model {
	var models []Model
	ojson.NewDoc(data).Get("models").ForEach(func(_, entry ojson.Result) bool {
		id := strings.TrimSpace(entry.Get("slug").String())
		if id == "" {
			return true
		}
		model := Model{
			ID:            id,
			DisplayName:   strings.TrimSpace(entry.Get("display_name").String()),
			ContextLength: int(entry.Get("context_window").Int()),
		}
		entry.Get("supported_reasoning_levels").ForEach(func(_, level ojson.Result) bool {
			if effort := strings.TrimSpace(level.Get("effort").String()); effort != "" {
				model.EffortLevels = append(model.EffortLevels, effort)
			}
			return true
		})
		entry.Get("input_modalities").ForEach(func(_, modality ojson.Result) bool {
			model.Images = model.Images || modality.String() == "image"
			return true
		})
		models = append(models, model)
		return true
	})
	return models
}

// Subscription implements SubscriptionReader with ChatGPT's account check,
// which says when the subscription renews, whether it will, and whether the
// current period is free.
func (s CodexSource) Subscription(ctx context.Context, client Client, auth *coreauth.Auth, _ *config.Config) (Subscription, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		base = "https://chatgpt.com"
	}
	headers := http.Header{}
	headers.Set("Accept", "application/json")
	data, errFetch := fetchJSON(ctx, client, auth, http.MethodGet, base+"/backend-api/accounts/check/v4-2023-04-27", nil, headers)
	if errFetch != nil {
		return Subscription{}, errFetch
	}
	return parseCodexSubscription(data), nil
}

func parseCodexSubscription(data []byte) Subscription {
	var out Subscription
	// The answer lists every account the sign-in can see; the one with a
	// subscription is the one whose limits are being used.
	ojson.NewDoc(data).Get("accounts").ForEach(func(_, account ojson.Result) bool {
		entitlement := account.Get("entitlement")
		if !entitlement.Get("has_active_subscription").Bool() {
			return true
		}
		cancels := parseTime(entitlement.Get("cancels_at").String())
		renews := parseTime(entitlement.Get("renews_at").String())
		willRenew := account.Get("last_active_subscription.will_renew")
		switch {
		case cancels != nil:
			out.EndsAt = cancels
		case willRenew.Exists() && !willRenew.Bool():
			// Not renewing, with no cancel date: it runs to the end of
			// what was paid for.
			if expires := parseTime(entitlement.Get("expires_at").String()); expires != nil {
				out.EndsAt = expires
			} else {
				out.EndsAt = renews
			}
		default:
			out.RenewsAt = renews
			// A discount of everything, still running: this period is free.
			discount := entitlement.Get("discount")
			if discount.Get("discount_type").String() == "percentage" && discount.Get("amount").Float() >= 100 {
				out.FreeUntil = parseTime(discount.Get("discount_expires_at").String())
			}
		}
		return false
	})
	return out
}
