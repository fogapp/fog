// The read half of the tool surface: statuses, logs, issues, backups,
// audit, system health. Outputs are compact views — statuses and
// summaries, never full spec dumps and never secrets — because every byte
// lands in an LLM's context window.
package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/config"
	"gitea.lan/matthew/fog/internal/dockerx"
	"gitea.lan/matthew/fog/internal/issues"
	"gitea.lan/matthew/fog/internal/metrics"
	"gitea.lan/matthew/fog/internal/offsite"
	"gitea.lan/matthew/fog/internal/store"
)

func (s *server) addReadTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_apps_list",
		Description: "List every app Fog manages with its live status: state, health, current revision, resource use, pending updates, open error count."},
		s.appsList)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_app_get",
		Description: "Detail for one app: status, source (image or git repo), latest revision, in-flight deploy progress, and recent deploy history with a diagnosis when the last deploy failed."},
		s.appGet)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_app_logs",
		Description: "The last N lines of an app's container logs (no streaming)."},
		s.appLogs)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_app_log_lines",
		Description: "The structured (JSON) lines an app's container wrote after a point in time, e.g. Thruster's request log with each response's duration and size, stamped by Docker. For a collector such as Glass: pass the previous answer's `next` as `since` to carry on without gaps or repeats. A call reads back at most the container's newest 2000 lines; when more than that was written after `since`, the answer starts at the oldest of them and says `skipped`."},
		s.appLogLines)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_issues_list",
		Description: "List configuration issues found by Fog's scanner. Default shows active (open + acknowledged) issues with severity, detail, and the suggested fix."},
		s.issuesList)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_issues_summary",
		Description: "Open issue counts by severity (critical/warning/info) and when the last scan ran."},
		s.issuesSummary)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_system_status",
		Description: "Fog version, app counts, open issue counts, and the latest host metrics sample (CPU, memory, disk, load)."},
		s.systemStatus)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_backups_list",
		Description: "List an app's recorded backups, newest first."},
		s.backupsList)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_audit_recent",
		Description: "Recent entries from Fog's audit log: who did what, when."},
		s.auditRecent)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_offsite_status",
		Description: "Offsite backup targets: each bucket's immutability grade, what it holds and costs, its lifecycle rule, when it last synced, and any offsite alarms (stale copies, failed syncs or verifies); and churnThisWeek, what the week's backups added by Drive folder or app, which is what the next uploads carry and later becomes hidden but billed."},
		s.offsiteStatus)
	mcp.AddTool(srv, &mcp.Tool{Name: "fog_postgres_outages",
		Description: "The latest stretches the shared Postgres (fog-postgres) could not be reached, newest first: when each began and ended (no end while it lasts), whether fog brought it about itself (planned, and why), and how many of each app's lost-connection errors were counted against it instead of filed."},
		s.postgresOutages)
}

// ---- postgres outages ----

type postgresOutagesIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many outages, newest first (default 20, at most 100)"`
}

type postgresOutagesOut struct {
	Outages []store.PGOutage `json:"outages"`
}

// postgresOutages is the outage record pgwatch keeps (internal/pgwatch),
// for a reader such as Glass that explains the apps' errors by it.
func (s *server) postgresOutages(_ context.Context, _ *mcp.CallToolRequest, in postgresOutagesIn) (*mcp.CallToolResult, postgresOutagesOut, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	outages, err := s.Store.RecentPGOutages(limit)
	if err != nil {
		return nil, postgresOutagesOut{}, err
	}
	if outages == nil {
		outages = []store.PGOutage{}
	}
	return nil, postgresOutagesOut{Outages: outages}, nil
}

// ---- offsite ----

type offsiteTargetView struct {
	Name        string  `json:"name"`
	Provider    string  `json:"provider"`
	Bucket      string  `json:"bucket"`
	Role        string  `json:"role"`
	Grade       string  `json:"grade"`
	GradeLabel  string  `json:"gradeLabel"`
	Fix         string  `json:"fix,omitempty"`
	Objects     int64   `json:"objects"`
	StoredBytes int64   `json:"storedBytes"`
	HiddenBytes int64   `json:"hiddenBytes"`
	MonthlyCost float64 `json:"monthlyCostUSD"`
	// LifecycleDays is how long the bucket keeps a hidden object before
	// deleting it, as last read: 0 is forever. Absent when unread.
	LifecycleDays *int   `json:"lifecycleDays,omitempty"`
	LastSyncAt    string `json:"lastSyncAt,omitempty"`
	LastError     string `json:"lastError,omitempty"`
}

type offsiteStatusOut struct {
	Targets []offsiteTargetView `json:"targets"`
	// Alarms are the active offsite notices: stale copies, failed syncs,
	// failed verifies.
	Alarms []string `json:"alarms"`
	// Churn is what this week's backups added that no earlier one held,
	// by Drive folder or app, largest first (ten at most): what the next
	// uploads carry, and what becomes hidden-but-billed once superseded.
	Churn []store.ChurnSource `json:"churnThisWeek,omitempty"`
}

func (s *server) offsiteStatus(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, offsiteStatusOut, error) {
	out := offsiteStatusOut{Targets: []offsiteTargetView{}, Alarms: []string{}}
	targets, err := s.Store.ListOffsiteTargets()
	if err != nil {
		return nil, out, err
	}
	// A failed read leaves every target's accounting at zero, as a failed
	// per-target read did.
	allTotals, totalsErr := s.Store.AllOffsiteCopyTotals()
	for _, t := range targets {
		v := offsiteTargetView{Name: t.Name, Provider: t.Provider, Bucket: t.Bucket, Role: t.Role, Grade: t.Grade,
			GradeLabel: offsite.GradeLabel(t.Grade), LastSyncAt: t.LastSyncAt, LastError: t.LastError}
		if p := offsite.ParseProbe(t.Probe); p != nil {
			v.Fix = p.Fix
		}
		if totalsErr == nil {
			totals := allTotals[t.ID]
			v.Objects, v.StoredBytes, v.HiddenBytes = totals.Stored, totals.StoredBytes, totals.HiddenBytes
			v.MonthlyCost = float64(totals.StoredBytes+totals.HiddenBytes) / 1e12 * t.PricePerTB
		}
		if days, ok := offsite.Lifecycle(s.Store, t.Name); ok {
			v.LifecycleDays = &days
		}
		out.Targets = append(out.Targets, v)
	}
	if notices, err := s.Store.ActiveNotices(); err == nil {
		for _, n := range notices {
			if strings.HasPrefix(n.Kind, "offsite-") {
				out.Alarms = append(out.Alarms, n.Title)
			}
		}
	}
	if churn, err := s.Store.ChurnSince(time.Now().Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339)); err == nil {
		out.Churn = churn[:min(10, len(churn))]
	}
	return nil, out, nil
}

// ---- apps ----

type appsListOut struct {
	Apps []apps.AppStatus `json:"apps"`
}

func (s *server) appsList(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, appsListOut, error) {
	if s.Engine == nil {
		return nil, appsListOut{}, errNoEngine
	}
	statuses, err := s.Engine.Statuses(ctx, true)
	if err != nil {
		return nil, appsListOut{}, err
	}
	if statuses == nil {
		statuses = []apps.AppStatus{}
	}
	return nil, appsListOut{Apps: statuses}, nil
}

type appArg struct {
	Name string `json:"name" jsonschema:"the app's name"`
}

type deployView struct {
	// ID is the deploy's own; Rev is the configuration it ran, shared by
	// every update and rollback until the configuration changes.
	ID         int64  `json:"id"`
	Rev        int64  `json:"rev"`
	Status     string `json:"status"`
	Actor      string `json:"actor"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

type appDetailOut struct {
	Status    apps.AppStatus `json:"status"`
	Source    apps.Source    `json:"source"`
	LatestRev int64          `json:"latestRev"`
	CreatedAt string         `json:"createdAt"`
	// InFlight is the live deploy stage when one is running.
	InFlight string       `json:"inFlight,omitempty"`
	Deploys  []deployView `json:"deploys"`
	// When the most recent deploy failed: the log tail and, when the log
	// matches a known failure shape, a plain-English diagnosis.
	LastFailureLog       string          `json:"lastFailureLog,omitempty"`
	LastFailureDiagnosis *apps.Diagnosis `json:"lastFailureDiagnosis,omitempty"`
}

func (s *server) appGet(ctx context.Context, _ *mcp.CallToolRequest, in appArg) (*mcp.CallToolResult, appDetailOut, error) {
	var out appDetailOut
	if s.Engine == nil {
		return nil, out, errNoEngine
	}
	app, err := s.Store.AppByName(in.Name)
	if err != nil {
		return nil, out, fmt.Errorf("no such app %q", in.Name)
	}
	statuses, err := s.Engine.Statuses(ctx, true)
	if err != nil {
		return nil, out, err
	}
	for _, st := range statuses {
		if st.Name == app.Name {
			out.Status = st
			break
		}
	}
	out.CreatedAt = app.CreatedAt
	if rev, err := s.Store.LatestRevision(app.ID); err == nil {
		out.LatestRev = rev.Rev
		if spec, err := apps.ParseSpec(rev.Spec); err == nil {
			// Source only — the full spec carries env values and host paths
			// the model doesn't need to see for status work.
			out.Source = sourceView(spec.Source)
		}
	}
	out.InFlight = s.Engine.DeployStage(app.Name)
	deploys, _ := s.Engine.DeploySummaries(app.ID, 5, 4000)
	out.Deploys = make([]deployView, 0, len(deploys))
	for _, d := range deploys {
		out.Deploys = append(out.Deploys, deployView{
			ID: d.ID, Rev: d.Rev, Status: d.Status, Actor: d.Actor,
			StartedAt: d.StartedAt, FinishedAt: d.FinishedAt,
		})
	}
	if len(deploys) > 0 && deploys[0].Status == "failed" {
		out.LastFailureLog = apps.LogTail(deploys[0].Log, 4000)
		out.LastFailureDiagnosis = apps.Diagnose(deploys[0].Log)
	}
	return nil, out, nil
}

// sourceView is an app's source as an assistant sees it: no build args
// (they carry tokens), and no password in the repo URL — an ssh:// URL can
// hold one, validation lets it through, and the model has no use for it.
func sourceView(src apps.Source) apps.Source {
	src.BuildArgs = nil
	if u, err := url.Parse(src.Repo); err == nil && u.User != nil {
		if _, has := u.User.Password(); has {
			src.Repo = u.Redacted()
		}
	}
	return src
}

// maxLogBytes bounds one logs call. Enough to hold any useful tail, small
// enough that a chatty container can't flood the client's context.
const maxLogBytes = 256 * 1024

type appLogsIn struct {
	Name    string `json:"name" jsonschema:"the app's name"`
	Tail    int    `json:"tail,omitempty" jsonschema:"how many trailing lines to return (default 200, max 1000)"`
	Process string `json:"process,omitempty" jsonschema:"a worker or sidecar process name; omit for the app's main container"`
}

type appLogsOut struct {
	Container string `json:"container"`
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (s *server) appLogs(ctx context.Context, _ *mcp.CallToolRequest, in appLogsIn) (*mcp.CallToolResult, appLogsOut, error) {
	var out appLogsOut
	if s.Docker == nil {
		return nil, out, errNoDocker
	}
	tail := in.Tail
	if tail <= 0 {
		tail = 200
	}
	if tail > 1000 {
		tail = 1000
	}
	// Main container unless a process is named — same selection as the web
	// log and exec endpoints, so a pg/worker sidecar never masquerades as
	// the app on Docker list-order luck.
	target, err := s.Docker.ProcessContainer(ctx, in.Name, in.Process)
	if errors.Is(err, dockerx.ErrNoProcess) {
		return nil, out, fmt.Errorf("no process %q for app %q", in.Process, in.Name)
	}
	if err != nil {
		return nil, out, fmt.Errorf("no container for app %q", in.Name)
	}
	rc, err := s.Docker.Logs(ctx, target.ID, false, fmt.Sprint(tail), false)
	if err != nil {
		return nil, out, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxLogBytes+1))
	if err != nil {
		return nil, out, err
	}
	out.Container = target.ID
	if len(b) > maxLogBytes {
		b, out.Truncated = b[:maxLogBytes], true
	}
	out.Logs = string(b)
	return nil, out, nil
}

// A log-lines call answers at most this many lines (a minute of a busy app
// behind Thruster is a few hundred), and reads at most logLinesBytes.
const (
	defaultLogLines = 2000
	maxLogLines     = 5000
	logLinesBytes   = 4 * 1024 * 1024
	// With no cursor, how far back the first read looks.
	logLinesLookback = 2 * time.Minute
	// How many of the container's newest lines a call asks Docker for
	// (logsSince), and so how far back it reads: a minute of a busy app is
	// a few hundred, so a collector calling every minute is answered whole
	// from the tail.
	logLinesTail = 2000
)

type appLogLinesIn struct {
	Name    string `json:"name" jsonschema:"the app's name"`
	Since   string `json:"since,omitempty" jsonschema:"RFC3339 time: only lines written after it (the previous answer's next); omitted, the last two minutes"`
	Limit   int    `json:"limit,omitempty" jsonschema:"most lines to return (default 2000, max 5000)"`
	Process string `json:"process,omitempty" jsonschema:"a worker or sidecar process name; omit for the app's main container"`
}

type appLogLinesOut struct {
	Container string     `json:"container"`
	Lines     []jsonLine `json:"lines"`
	// Next is where the following call starts: the newest line read, JSON
	// or not, or since itself when nothing new was written.
	Next      string `json:"next"`
	Truncated bool   `json:"truncated,omitempty"`
	// Skipped says more was written after since than one call reads back
	// (logLinesTail): the lines between since and the first one read are
	// not in this answer, and the next call carries on from Next.
	Skipped bool `json:"skipped,omitempty"`
}

func (s *server) appLogLines(ctx context.Context, _ *mcp.CallToolRequest, in appLogLinesIn) (*mcp.CallToolResult, appLogLinesOut, error) {
	out := appLogLinesOut{Lines: []jsonLine{}}
	if s.Docker == nil {
		return nil, out, errNoDocker
	}
	since := time.Now().Add(-logLinesLookback)
	if in.Since != "" {
		t, err := time.Parse(time.RFC3339Nano, in.Since)
		if err != nil {
			return nil, out, fmt.Errorf("since %q is not an RFC3339 time", in.Since)
		}
		since = t
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultLogLines
	}
	limit = min(limit, maxLogLines)
	target, err := s.Docker.ProcessContainer(ctx, in.Name, in.Process)
	if errors.Is(err, dockerx.ErrNoProcess) {
		return nil, out, fmt.Errorf("no process %q for app %q", in.Process, in.Name)
	}
	if err != nil {
		return nil, out, fmt.Errorf("no container for app %q", in.Name)
	}
	text, skipped, err := s.logsSince(ctx, target.ID, since)
	if err != nil {
		return nil, out, err
	}
	lines, last, truncated := jsonLines(bytes.NewReader(text), since, limit, logLinesBytes)
	if last.IsZero() {
		last = since
	}
	out.Container, out.Lines, out.Truncated, out.Skipped = target.ID, lines, truncated, skipped
	out.Next = last.UTC().Format(time.RFC3339Nano)
	return nil, out, nil
}

// logsSince is what the container wrote from since on, among its newest
// logLinesTail lines: Docker finds a tail by reading back from the end of
// the log, so a call costs the same however far behind its cursor is.
// Docker answers a plain since by decoding the whole log from its first
// line instead (30 MB a container under fog's log-opts): up to tens of
// seconds, past Glass's 15 s read timeout, so a collector that fell more
// than a tail behind was never answered, never moved its cursor, and asked
// again every minute for good. So there is no plain read: when the tail
// does not reach back to since (reachesBack), skipped says so and the
// answer starts at the tail's oldest line — the lines before it are lost
// to the collector, rather than everything after them.
func (s *server) logsSince(ctx context.Context, id string, since time.Time) (text []byte, skipped bool, err error) {
	rc, err := s.Docker.LogsTailSince(ctx, id, dockerSince(since), logLinesTail)
	if err != nil {
		return nil, false, err
	}
	defer rc.Close()
	// One longest line past logLinesBytes, so that jsonLines, which stops at
	// the end of the line that crosses it, stops on a whole line.
	read := logLinesBytes + logLineMaxBytes
	b, err := io.ReadAll(io.LimitReader(rc, int64(read)))
	if err != nil {
		return nil, false, err
	}
	tail := logLinesTail
	if len(b) == read {
		// Cut short, so its count of lines says nothing: only its first
		// line can show it reached back.
		tail = 0
	}
	return b, !reachesBack(b, since, tail), nil
}

// ---- issues ----

type issuesListIn struct {
	Status string `json:"status,omitempty" jsonschema:"filter: active (open + acked, the default), open, acked, resolved, or all"`
}

// issueView is the store row minus internals (hashes, notify bookkeeping,
// raw data payload) plus the display category the UI shows.
type issueView struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Category  string `json:"category,omitempty"`
	Severity  string `json:"severity"`
	Status    string `json:"status"`
	App       string `json:"app,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	Fix       string `json:"fix,omitempty"`
	FirstSeen string `json:"firstSeen"`
	LastSeen  string `json:"lastSeen"`
	AckedAt   string `json:"ackedAt,omitempty"`
}

type issuesListOut struct {
	LastScanAt string      `json:"lastScanAt,omitempty"`
	Issues     []issueView `json:"issues"`
}

func (s *server) issuesList(_ context.Context, _ *mcp.CallToolRequest, in issuesListIn) (*mcp.CallToolResult, issuesListOut, error) {
	var out issuesListOut
	var statuses []string
	switch in.Status {
	case "", "active":
		statuses = []string{"open", "acked"}
	case "open", "acked", "resolved":
		statuses = []string{in.Status}
	case "all":
		statuses = nil
	default:
		return nil, out, fmt.Errorf("status must be one of active, open, acked, resolved, all")
	}
	list, err := s.Store.ListIssues(statuses, 100)
	if err != nil {
		return nil, out, err
	}
	out.Issues = make([]issueView, 0, len(list))
	for _, i := range list {
		out.Issues = append(out.Issues, issueView{
			ID: i.ID, Kind: i.Kind, Category: issues.Categories[i.Kind],
			Severity: i.Severity, Status: i.Status, App: i.AppName,
			Subject: i.Subject, Title: i.Title, Detail: i.Detail, Fix: i.Fix,
			FirstSeen: i.FirstSeen, LastSeen: i.LastSeen, AckedAt: i.AckedAt,
		})
	}
	out.LastScanAt = s.lastScan()
	return nil, out, nil
}

type issuesSummaryOut struct {
	Critical   int64  `json:"critical"`
	Warning    int64  `json:"warning"`
	Info       int64  `json:"info"`
	LastScanAt string `json:"lastScanAt,omitempty"`
}

func (s *server) issuesSummary(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, issuesSummaryOut, error) {
	counts, err := s.Store.CountOpenIssues()
	if err != nil {
		return nil, issuesSummaryOut{}, err
	}
	return nil, issuesSummaryOut{
		Critical:   counts["critical"],
		Warning:    counts["warning"],
		Info:       counts["info"],
		LastScanAt: s.lastScan(),
	}, nil
}

func (s *server) lastScan() string {
	if s.Issues == nil {
		return ""
	}
	return s.Issues.LastScan()
}

// ---- system ----

type systemStatusOut struct {
	Version     string           `json:"version"`
	AppsTotal   int              `json:"appsTotal"`
	AppsRunning int              `json:"appsRunning"`
	Issues      map[string]int64 `json:"openIssues"`
	// Latest host metrics sample; absent until the sampler has one.
	Metrics *metrics.Sample `json:"metrics,omitempty"`
}

func (s *server) systemStatus(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, systemStatusOut, error) {
	out := systemStatusOut{Version: config.Version}
	if s.Engine != nil {
		if statuses, err := s.Engine.Statuses(ctx, false); err == nil {
			out.AppsTotal = len(statuses)
			for _, st := range statuses {
				if st.State == "running" {
					out.AppsRunning++
				}
			}
		}
	}
	if counts, err := s.Store.CountOpenIssues(); err == nil {
		out.Issues = counts
	}
	if s.Metrics != nil {
		if series := s.Metrics.Series(); len(series) > 0 {
			latest := series[len(series)-1]
			out.Metrics = &latest
		}
	}
	return nil, out, nil
}

// ---- backups + audit ----

type backupView struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	SizeBytes  int64  `json:"sizeBytes"`
	CreatedAt  string `json:"createdAt"`
	Format     string `json:"format,omitempty"`
	VerifiedAt string `json:"verifiedAt,omitempty"`
}

type backupsListIn struct {
	App string `json:"app" jsonschema:"the app whose backups to list"`
}

type backupsListOut struct {
	Backups []backupView `json:"backups"`
}

func (s *server) backupsList(_ context.Context, _ *mcp.CallToolRequest, in backupsListIn) (*mcp.CallToolResult, backupsListOut, error) {
	var out backupsListOut
	app, err := s.Store.AppByName(in.App)
	if err != nil {
		return nil, out, fmt.Errorf("no such app %q", in.App)
	}
	backups, err := s.Store.ListBackups(app.ID, 20)
	if err != nil {
		return nil, out, err
	}
	out.Backups = make([]backupView, 0, len(backups))
	for _, b := range backups {
		out.Backups = append(out.Backups, backupView{
			ID: b.ID, Kind: b.Kind, SizeBytes: b.SizeBytes,
			CreatedAt: b.CreatedAt, Format: b.Format, VerifiedAt: b.VerifiedAt,
		})
	}
	return nil, out, nil
}

type auditRecentIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many entries to return (default 50, max 200)"`
}

type auditRecentOut struct {
	Entries []store.AuditEntry `json:"entries"`
}

func (s *server) auditRecent(_ context.Context, _ *mcp.CallToolRequest, in auditRecentIn) (*mcp.CallToolResult, auditRecentOut, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	entries, err := s.Store.RecentAudit(limit)
	if err != nil {
		return nil, auditRecentOut{}, err
	}
	if entries == nil {
		entries = []store.AuditEntry{}
	}
	return nil, auditRecentOut{Entries: entries}, nil
}
