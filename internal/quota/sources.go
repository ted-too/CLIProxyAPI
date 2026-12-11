package quota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/antigravity"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	maxQuotaBody = 4 << 20
	// maxErrorMessage caps how much of a provider's error text is kept.
	maxErrorMessage = 160
)

// Client makes credentialed upstream calls. *coreauth.Manager implements it.
type Client interface {
	NewHttpRequest(ctx context.Context, auth *coreauth.Auth, method, targetURL string, body []byte, headers http.Header) (*http.Request, error)
	HttpRequest(ctx context.Context, auth *coreauth.Auth, req *http.Request) (*http.Response, error)
}

// Source reads one provider's quota state into the shared model. Adding a
// provider to quota-aware routing means adding a Source; nothing else in the
// routing or reporting code is provider-specific.
type Source interface {
	Provider() string
	Fetch(ctx context.Context, client Client, auth *coreauth.Auth, cfg *config.Config) (windows []Window, resets []BankedReset, plan string, err error)
}

// LiveObserver is implemented by sources whose provider reports usage on
// ordinary responses. The proxy already keeps the latest such report on the
// credential, so these numbers cost no extra upstream call.
type LiveObserver interface {
	// Observe returns the windows visible in the credential's latest
	// response and when that response was seen. Only ID, Kind, Label,
	// UsedPercent and ResetsAt need to be set.
	Observe(auth *coreauth.Auth) ([]Window, time.Time)
}

// ActionError is a failed read the account owner can fix, with where to go.
type ActionError struct {
	Status  int
	Message string
	// Kind names the fix; ActionVerifyAccount is the only one so far.
	Kind string
	// URL is where the owner goes to do it. Empty when the provider gave none.
	URL string
}

// ActionVerifyAccount means the provider wants the owner to verify the account.
const ActionVerifyAccount = "verify_account"

func (e *ActionError) Error() string {
	return fmt.Sprintf("status %d: %s", e.Status, e.Message)
}

// googleAccountsURL returns raw only when it is a plain https link to Google
// Accounts. A recovery link from a response body is shown to the owner as a
// button, so nothing else is passed through.
func googleAccountsURL(raw string) string {
	parsed, errParse := url.Parse(strings.TrimSpace(raw))
	if errParse != nil || parsed.Scheme != "https" || parsed.Host != "accounts.google.com" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

// antigravityActionError recognises a Cloud Code refusal that asks the owner
// to verify the account.
func antigravityActionError(status int, body []byte) *ActionError {
	if status != http.StatusForbidden {
		return nil
	}
	root := ojson.NewDoc(body).Get("error")
	required, link := false, ""
	root.Get("details").ForEach(func(_, detail ojson.Result) bool {
		if detail.Get("reason").String() == "VALIDATION_REQUIRED" {
			required = true
		}
		if link == "" {
			link = googleAccountsURL(detail.Get("metadata.validation_url").String())
		}
		if link == "" {
			link = googleAccountsURL(detail.Get("metadata.validationUrl").String())
		}
		return true
	})
	if !required && link == "" {
		return nil
	}
	message := strings.TrimSpace(root.Get("message").String())
	if message == "" {
		message = "Verify your account to continue."
	}
	if len(message) > maxErrorMessage {
		message = message[:maxErrorMessage]
	}
	return &ActionError{Status: status, Message: message, Kind: ActionVerifyAccount, URL: link}
}

// statusError is a non-2xx answer with its body, for callers that read it.
type statusError struct {
	status int
	body   []byte
	text   string
}

func (e *statusError) Error() string { return e.text }

func fetchJSON(ctx context.Context, client Client, auth *coreauth.Auth, method, targetURL string, body []byte, headers http.Header) ([]byte, error) {
	req, errNew := client.NewHttpRequest(ctx, auth, method, targetURL, body, headers)
	if errNew != nil {
		return nil, errNew
	}
	resp, errDo := client.HttpRequest(ctx, auth, req)
	if errDo != nil {
		return nil, errDo
	}
	defer func() { _ = resp.Body.Close() }()
	data, errRead := io.ReadAll(io.LimitReader(resp.Body, maxQuotaBody))
	if errRead != nil {
		return nil, errRead
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The provider's own words say what to do about it, for example
		// "Verify your account to continue."
		if message := strings.TrimSpace(ojson.NewDoc(data).Get("error.message").String()); message != "" {
			if len(message) > maxErrorMessage {
				message = message[:maxErrorMessage]
			}
			return nil, &statusError{status: resp.StatusCode, body: data, text: fmt.Sprintf("status %d: %s", resp.StatusCode, message)}
		}
		return nil, &statusError{status: resp.StatusCode, body: data, text: fmt.Sprintf("status %d", resp.StatusCode)}
	}
	return data, nil
}

// ClaudeSource reads Claude subscription limits and banked resets.
type ClaudeSource struct {
	// BaseURL overrides the Anthropic API origin (tests).
	BaseURL string
}

// Provider implements Source.
func (ClaudeSource) Provider() string { return "claude" }

// Claude names the windows a banked reset clears with these keys; using them
// as window IDs keeps the two sides joined without a translation table.
const (
	claudeWindowSession = "five_hour"
	claudeWindowWeekly  = "seven_day"
	claudeWindowScoped  = "seven_day_overage_included"
)

// Fetch implements Source. Banked resets are only returned when the request
// asks for them and identifies itself as Claude Code.
func (s ClaudeSource) Fetch(ctx context.Context, client Client, auth *coreauth.Auth, cfg *config.Config) ([]Window, []BankedReset, string, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	headers := http.Header{}
	headers.Set("anthropic-beta", "oauth-2025-04-20")
	headers.Set("User-Agent", "claude-cli/"+helps.DefaultClaudeVersion(cfg)+" (external, cli)")
	data, errFetch := fetchJSON(ctx, client, auth, http.MethodGet, base+"/api/oauth/usage?cedar_ember=1&skip_spend=1", nil, headers)
	if errFetch != nil {
		return nil, nil, "", errFetch
	}
	windows, resets, plan := parseClaudeUsage(data)
	return windows, resets, plan, nil
}

func parseClaudeUsage(data []byte) ([]Window, []BankedReset, string) {
	doc := ojson.NewDoc(data)
	var windows []Window
	scoped := 0
	doc.Get("limits").ForEach(func(_, limit ojson.Result) bool {
		w := Window{UsedPercent: clampPercent(limit.Get("percent").Float()), ResetsAt: parseTime(limit.Get("resets_at").String())}
		if precise := limit.Get("percent_precise"); precise.Exists() {
			w.UsedPercent = clampPercent(precise.Float())
		}
		switch limit.Get("kind").String() {
		case "session":
			w.ID, w.Kind, w.Label = claudeWindowSession, KindSession, "5-hour limit"
		case "weekly_all":
			w.ID, w.Kind, w.Label = claudeWindowWeekly, KindWeekly, "Weekly limit"
		case "weekly_scoped":
			name := strings.TrimSpace(limit.Get("scope.model.display_name").String())
			if name == "" {
				return true
			}
			w.ID, w.Kind, w.Label = claudeWindowScoped, KindWeekly, "Weekly "+name+" limit"
			if scoped > 0 {
				w.ID = claudeWindowScoped + ":" + strings.ToLower(name)
			}
			scoped++
			w.Models = []string{strings.ToLower(name)}
		default:
			return true
		}
		windows = append(windows, w)
		return true
	})
	if len(windows) == 0 {
		// Older payloads only carry the two top-level objects.
		for _, legacy := range []struct{ path, id, kind, label string }{
			{"five_hour", claudeWindowSession, KindSession, "5-hour limit"},
			{"seven_day", claudeWindowWeekly, KindWeekly, "Weekly limit"},
		} {
			node := doc.Get(legacy.path)
			if !node.IsObject() {
				continue
			}
			windows = append(windows, Window{ID: legacy.id, Kind: legacy.kind, Label: legacy.label, UsedPercent: clampPercent(node.Get("utilization").Float()), ResetsAt: parseTime(node.Get("resets_at").String())})
		}
	}

	var resets []BankedReset
	program := doc.Get("cedar_ember")
	if program.Get("eligible").Bool() {
		program.Get("grants").ForEach(func(_, grant ojson.Result) bool {
			reset := BankedReset{
				ID:                grant.Get("id").String(),
				Label:             grant.Get("label").String(),
				Count:             int(grant.Get("resets_left").Int()),
				ExpiresAt:         parseTime(grant.Get("ends_at").String()),
				Usable:            grant.Get("usable_now").Bool() && !grant.Get("paused").Bool(),
				RequiresLimit:     grant.Get("use_requires_limit").Bool(),
				UnavailableReason: grant.Get("unavailable_reason").String(),
			}
			grant.Get("clears").ForEach(func(_, key ojson.Result) bool {
				if id := strings.TrimSpace(key.String()); id != "" {
					reset.Clears = append(reset.Clears, id)
				}
				return true
			})
			if reset.ID != "" {
				resets = append(resets, reset)
			}
			return true
		})
	}
	return windows, resets, strings.TrimSpace(program.Get("event_props.tier").String())
}

// Observe implements LiveObserver from the unified rate-limit headers Claude
// sends on every response.
func (ClaudeSource) Observe(auth *coreauth.Auth) ([]Window, time.Time) {
	if auth == nil || len(auth.Quota.Signals) == 0 || auth.Quota.ObservedAt.IsZero() {
		return nil, time.Time{}
	}
	return claudeReportedWindows(auth.Quota.Signals), auth.Quota.ObservedAt.UTC()
}

// ReportedWindows implements ScopeObserver. Claude puts a limit's figures on
// a response only when the response's model draws on that limit.
func (ClaudeSource) ReportedWindows(signals map[string]string) []string {
	var ids []string
	for _, w := range claudeReportedWindows(signals) {
		ids = append(ids, w.ID)
	}
	return ids
}

// claudeReportedWindows reads the limit windows one response reported.
func claudeReportedWindows(observed map[string]string) []Window {
	if len(observed) == 0 {
		return nil
	}
	signals := make(map[string]string, len(observed))
	for key, value := range observed {
		signals[strings.ToLower(key)] = strings.TrimSpace(value)
	}
	var windows []Window
	for _, claim := range []struct{ header, id, kind, label string }{
		{"5h", claudeWindowSession, KindSession, "5-hour limit"},
		{"7d", claudeWindowWeekly, KindWeekly, "Weekly limit"},
		{"7d_oi", claudeWindowScoped, KindWeekly, ""},
	} {
		prefix := "anthropic-ratelimit-unified-" + claim.header + "-"
		utilization, errParse := strconv.ParseFloat(signals[prefix+"utilization"], 64)
		if errParse != nil {
			continue
		}
		w := Window{ID: claim.id, Kind: claim.kind, Label: claim.label, UsedPercent: clampPercent(utilization * 100)}
		if epoch, errEpoch := strconv.ParseInt(signals[prefix+"reset"], 10, 64); errEpoch == nil && epoch > 0 {
			resets := time.Unix(epoch, 0).UTC()
			w.ResetsAt = &resets
		}
		windows = append(windows, w)
	}
	return windows
}

// AntigravitySource reads Antigravity limits and banked resets from the
// Cloud Code endpoint the agent's own traffic is billed against.
type AntigravitySource struct {
	// BaseURL overrides the Cloud Code origin (tests).
	BaseURL string
	// Hosts overrides the list of origins tried in order (tests).
	Hosts []string
}

// Provider implements Source.
func (AntigravitySource) Provider() string { return "antigravity" }

// antigravityQuotaHosts are tried in order. One host can refuse an account, or
// answer with only the Claude and GPT allowance, while another answers in
// full, so buckets are gathered until the Gemini allowance is among them.
var antigravityQuotaHosts = []string{
	"https://daily-cloudcode-pa.googleapis.com",
	"https://daily-cloudcode-pa.sandbox.googleapis.com",
	"https://cloudcode-pa.googleapis.com",
}

// Fetch implements Source.
func (s AntigravitySource) Fetch(ctx context.Context, client Client, auth *coreauth.Auth, _ *config.Config) ([]Window, []BankedReset, string, error) {
	hosts := antigravityQuotaHosts
	if base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/"); base != "" {
		hosts = []string{base}
	}
	if len(s.Hosts) > 0 {
		hosts = s.Hosts
	}
	project := ""
	if auth != nil && auth.Metadata != nil {
		if pid, ok := auth.Metadata["project_id"].(string); ok {
			project = antigravity.NormalizeQuotaProjectID(pid)
		}
	}
	if project == "" {
		return nil, nil, "", fmt.Errorf("credential has no project id yet")
	}
	body := ojson.NewDocString("{}")
	if errSet := body.Set("project", project); errSet != nil {
		return nil, nil, "", errSet
	}
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")

	var windows []Window
	var resets []BankedReset
	var firstErr error
	var action *ActionError
	answered := false
	seen := make(map[string]struct{})
	for _, host := range hosts {
		data, errFetch := fetchJSON(ctx, client, auth, http.MethodPost, strings.TrimRight(host, "/")+"/v1internal:retrieveUserQuotaSummary", body.Bytes(), headers.Clone())
		if errFetch != nil {
			if firstErr == nil {
				firstErr = errFetch
			}
			var refused *statusError
			if errors.As(errFetch, &refused) && (action == nil || action.URL == "") {
				if found := antigravityActionError(refused.status, refused.body); found != nil {
					action = found
				}
			}
			if ctx.Err() != nil {
				break
			}
			continue
		}
		answered = true
		gotWindows, gotResets := parseAntigravityQuota(data, time.Now())
		hasGemini := false
		for _, w := range gotWindows {
			if _, dup := seen[w.ID]; !dup {
				seen[w.ID] = struct{}{}
				windows = append(windows, w)
			}
		}
		for id := range seen {
			if strings.HasPrefix(strings.ToLower(id), "gemini-") {
				hasGemini = true
			}
		}
		if len(resets) == 0 {
			resets = gotResets
		}
		if hasGemini {
			break
		}
	}
	if len(windows) > 0 || answered {
		return windows, resets, "", nil
	}
	if action != nil {
		return nil, nil, "", action
	}
	return nil, nil, "", firstErr
}

// unstartedSlack is how far a reported reset time may be from "now plus the
// whole window" and still mean the window has not started.
const unstartedSlack = 5 * time.Minute

// antigravityWindowLength is how long a bucket's window runs once started.
func antigravityWindowLength(window string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "weekly":
		return 7 * 24 * time.Hour
	case "5h":
		return 5 * time.Hour
	}
	return 0
}

// parseAntigravityQuota reads the limit windows and banked resets from a
// quota summary read at now.
func parseAntigravityQuota(data []byte, now time.Time) ([]Window, []BankedReset) {
	root := ojson.NewDoc(data).Get("@this")
	if nested := root.Get("quotaSummary"); nested.IsObject() {
		root = nested
	}
	var windows []Window
	root.Get("groups").ForEach(func(_, group ojson.Result) bool {
		groupName := strings.TrimSpace(group.Get("displayName").String())
		group.Get("buckets").ForEach(func(_, bucket ojson.Result) bool {
			id := strings.TrimSpace(bucket.Get("bucketId").String())
			if id == "" {
				return true
			}
			w := Window{ID: id, Kind: KindWeekly, ResetsAt: parseTime(bucket.Get("resetTime").String())}
			if strings.EqualFold(bucket.Get("window").String(), "5h") {
				w.Kind = KindSession
			}
			w.Label = strings.TrimSpace(groupName + ": " + bucket.Get("window").String())
			if remaining := bucket.Get("remainingFraction"); remaining.Exists() {
				w.UsedPercent = clampPercent((1 - remaining.Float()) * 100)
			}
			// A window nobody has used yet is reported with a reset time of
			// "now plus the whole window", which moves with every read. That
			// is no deadline: its clock starts at first use.
			if length := antigravityWindowLength(bucket.Get("window").String()); w.ResetsAt != nil && w.UsedPercent <= 0 && length > 0 {
				if off := w.ResetsAt.Sub(now.Add(length)); off > -unstartedSlack && off < unstartedSlack {
					w.ResetsAt = nil
				}
			}
			// Third-party models share one group; everything else is Gemini's.
			if strings.HasPrefix(id, "3p") {
				w.Models = []string{"claude", "gpt"}
			} else {
				w.ExceptModels = []string{"claude", "gpt"}
			}
			windows = append(windows, w)
			return true
		})
		return true
	})

	var resets []BankedReset
	list := root.Get("bankedResets")
	if !list.Exists() {
		list = root.Get("banked_resets")
	}
	list.ForEach(func(_, item ojson.Result) bool {
		first := func(paths ...string) ojson.Result {
			for _, path := range paths {
				if value := item.Get(path); value.Exists() {
					return value
				}
			}
			return ojson.Result{}
		}
		reset := BankedReset{
			ID:                first("resetId", "reset_id").String(),
			Label:             first("displayLabel", "display_label").String(),
			Count:             int(first("remainingCount", "remaining_count").Int()),
			ExpiresAt:         parseTime(first("expireTime", "expire_time").String()),
			UnavailableReason: first("ineligibleReason", "ineligible_reason").String(),
		}
		reset.Usable = first("claimable").Bool()
		reset.RequiresLimit = strings.Contains(strings.ToUpper(reset.UnavailableReason), "USAGE_BELOW_THRESHOLD")
		first("bucketIds", "bucket_ids").ForEach(func(_, id ojson.Result) bool {
			if value := strings.TrimSpace(id.String()); value != "" {
				reset.Clears = append(reset.Clears, value)
			}
			return true
		})
		if reset.ID != "" {
			if reset.Count == 0 && reset.Usable {
				reset.Count = 1
			}
			resets = append(resets, reset)
		}
		return true
	})
	return windows, resets
}
