// Package sync runs store synchronisations: full / delta, manual / scheduled,
// one run per store at a time, cancellable, with progress and logs in the DB.
package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oxisoft/oxilytics/internal/fx"
	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/settings"
	"github.com/oxisoft/oxilytics/internal/store"
)

var (
	ErrAlreadyRunning = errors.New("sync already running for this store")
	ErrNotConfigured  = errors.New("store not configured")
	ErrNotRunning     = errors.New("no running sync")
)

// Ingester is implemented per store (appstore, googleplay).
type Ingester interface {
	Store() models.Store
	// DiscoverApps upserts the catalogue and returns active apps.
	DiscoverApps(ctx context.Context, rc *RunContext) ([]models.App, error)
	// SyncApp ingests everything for one app in the run's range.
	SyncApp(ctx context.Context, rc *RunContext, app models.App) error
}

// ConcurrentIngester lets an ingester opt into syncing several apps at once.
// Ingesters that do not implement it stay sequential.
type ConcurrentIngester interface {
	// AppConcurrency is how many apps may be in flight simultaneously.
	AppConcurrency() int
}

// SelfCheckingIngester lets an ingester validate its own assumptions about the
// upstream API once per run, before any app is synced.
//
// Added after a silent failure that lasted months: the App Store ingester asked
// Apple for report names that do not exist, so every run finished "successfully"
// having stored nothing. A run that cannot possibly collect data should fail,
// not succeed quietly.
type SelfCheckingIngester interface {
	VerifyReportNames(ctx context.Context, rc *RunContext, apps []models.App) error
}

// SalesIngester lets an ingester import sales and revenue reports once per
// run, after the per-app sync (OL-38). Sales are an extra: a failure here is
// logged as a warning and never fails the download sync.
type SalesIngester interface {
	SyncSales(ctx context.Context, rc *RunContext) error
}

// FXFetcher returns ECB reference rates from since (YYYY-MM-DD) on.
type FXFetcher func(ctx context.Context, since string, now time.Time) ([]fx.Rate, error)

// Engine owns running syncs.
type Engine struct {
	db        *store.DB
	settings  *settings.Service
	ingesters map[models.Store]Ingester
	tz        *time.Location
	// FX fetches exchange rates for sales; nil disables the step (tests).
	FX FXFetcher

	mu      sync.Mutex
	running map[models.Store]*runHandle
}

type runHandle struct {
	run    *models.SyncRun
	cancel context.CancelFunc
	done   chan struct{}
}

func NewEngine(db *store.DB, st *settings.Service, tz *time.Location, ingesters ...Ingester) *Engine {
	e := &Engine{db: db, settings: st, tz: tz, ingesters: map[models.Store]Ingester{}, running: map[models.Store]*runHandle{},
		FX: func(ctx context.Context, since string, now time.Time) ([]fx.Rate, error) { return fx.Fetch(ctx, nil, since, now) }}
	for _, in := range ingesters {
		e.ingesters[in.Store()] = in
	}
	return e
}

func (e *Engine) Configured(st models.Store) bool { _, ok := e.ingesters[st]; return ok }

// Recover marks runs left running by a previous process as interrupted.
func (e *Engine) Recover(ctx context.Context) error {
	n, err := e.db.MarkInterruptedRuns(ctx)
	if n > 0 {
		slog.Warn("marked interrupted sync runs", "count", n)
	}
	return err
}

// Start enqueues and immediately runs a sync in a goroutine.
func (e *Engine) Start(ctx context.Context, st models.Store, mode models.SyncMode, trigger models.SyncTrigger, requestedBy *int64) (*models.SyncRun, error) {
	in, ok := e.ingesters[st]
	if !ok {
		return nil, ErrNotConfigured
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, busy := e.running[st]; busy {
		return nil, ErrAlreadyRunning
	}
	run := &models.SyncRun{Store: st, Mode: mode, Trigger: trigger, RequestedBy: requestedBy}
	if err := e.db.CreateSyncRun(ctx, run); err != nil {
		return nil, err
	}
	rctx, cancel := context.WithCancel(context.Background())
	h := &runHandle{run: run, cancel: cancel, done: make(chan struct{})}
	e.running[st] = h
	go e.execute(rctx, in, h)
	return run, nil
}

// Cancel stops the running sync for a store.
func (e *Engine) Cancel(st models.Store) error {
	e.mu.Lock()
	h, ok := e.running[st]
	e.mu.Unlock()
	if !ok {
		return ErrNotRunning
	}
	h.cancel()
	return nil
}

// Running returns the in-flight run for a store, if any.
func (e *Engine) Running(st models.Store) *models.SyncRun {
	e.mu.Lock()
	defer e.mu.Unlock()
	if h, ok := e.running[st]; ok {
		return h.run
	}
	return nil
}

// Wait blocks until the store's run finishes (tests).
func (e *Engine) Wait(st models.Store) {
	e.mu.Lock()
	h, ok := e.running[st]
	e.mu.Unlock()
	if ok {
		<-h.done
	}
}

// Stop cancels all runs and waits for them (shutdown).
func (e *Engine) Stop() {
	e.mu.Lock()
	hs := make([]*runHandle, 0, len(e.running))
	for _, h := range e.running {
		h.cancel()
		hs = append(hs, h)
	}
	e.mu.Unlock()
	for _, h := range hs {
		<-h.done
	}
}

// RunContext is passed to ingesters: range, checkpoints, logging, counters.
type RunContext struct {
	Run         *models.SyncRun
	DB          *store.DB
	Mode        models.SyncMode
	From, To    string // YYYY-MM-DD inclusive
	OverlapDays int
	Suggest     bool
	Settings    map[string]string // all settings at run start
	Log         func(level string, appID *int64, format string, args ...any)
	AddRows     func(metrics, reviews int64)
	Stats       *Stats
}

type Stats struct {
	mu        sync.Mutex
	APICalls  int64                 `json:"api_calls"`
	Bytes     int64                 `json:"bytes"`
	Apps      map[string]*AppStat   `json:"apps"`
	Steps     map[string]int64      `json:"step_ms"`
	Errors    int                   `json:"errors"`
}

type AppStat struct {
	Name    string `json:"name"`
	Metrics int64  `json:"metrics"`
	Reviews int64  `json:"reviews"`
	Errors  int    `json:"errors"`
	MS      int64  `json:"ms"`
}

func (s *Stats) app(id int64, name string) *AppStat {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := fmt.Sprint(id)
	if s.Apps[k] == nil {
		s.Apps[k] = &AppStat{Name: name}
	}
	return s.Apps[k]
}

func (s *Stats) AddBytes(n int64) { s.mu.Lock(); s.Bytes += n; s.APICalls++; s.mu.Unlock() }

func (e *Engine) execute(ctx context.Context, in Ingester, h *runHandle) {
	run := h.run
	st := in.Store()
	defer func() {
		e.mu.Lock()
		delete(e.running, st)
		e.mu.Unlock()
		close(h.done)
	}()
	bg := context.Background()
	log := func(level string, appID *int64, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		slog.Log(bg, slogLevel(level), msg, "run", run.ID, "store", st)
		_ = e.db.AddSyncLog(bg, run.ID, level, appID, msg)
	}

	all, err := e.settings.All(bg)
	if err != nil {
		e.finish(run, models.SyncFailed, err, nil)
		return
	}
	overlap := settings.Int(all, settings.KeyOverlapDays, 3)
	rc := &RunContext{Run: run, DB: e.db, Mode: run.Mode, OverlapDays: overlap, Suggest: settings.Bool(all, settings.KeyProductsSuggest), Log: log, Settings: all,
		Stats: &Stats{Apps: map[string]*AppStat{}, Steps: map[string]int64{}}}

	today := time.Now().In(e.tz)
	rc.To = today.AddDate(0, 0, -1).Format("2006-01-02")
	if run.Mode == models.SyncFull {
		rc.From = "2008-07-10" // App Store launch; ingesters clamp to what the store has
	} else {
		rc.From = today.AddDate(0, 0, -overlap-1).Format("2006-01-02") // ingesters extend per-app from checkpoints
	}

	var rowsMetrics, rowsReviews int64
	var pmu sync.Mutex
	rc.AddRows = func(m, r int64) {
		pmu.Lock()
		rowsMetrics += m
		rowsReviews += r
		pmu.Unlock()
	}

	log("info", nil, "run %d started: %s %s, range %s..%s", run.ID, st, run.Mode, rc.From, rc.To)
	apps, err := in.DiscoverApps(ctx, rc)
	if err != nil {
		log("error", nil, "discover apps: %v", err)
		e.finish(run, statusFor(ctx, err), err, rc.Stats)
		return
	}
	if err := e.db.StartSyncRun(bg, run.ID, rc.From, rc.To, len(apps)); err != nil {
		e.finish(run, models.SyncFailed, err, rc.Stats)
		return
	}
	// Fail fast if the upstream API no longer matches our assumptions, rather
	// than syncing 19 apps and reporting success with an empty database.
	if sc, ok := in.(SelfCheckingIngester); ok {
		if err := sc.VerifyReportNames(ctx, rc, apps); err != nil {
			log("error", nil, "%v", err)
			e.finish(run, statusFor(ctx, err), err, rc.Stats)
			return
		}
	}
	log("info", nil, "%d active apps", len(apps))

	failed := 0
	var appErrs []error
	var fatal error
	var resMu sync.Mutex // guards failed, appErrs, fatal, run.AppsDone
	stopTicker := make(chan struct{})
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				pmu.Lock()
				m, r := rowsMetrics, rowsReviews
				pmu.Unlock()
				resMu.Lock()
				done := run.AppsDone
				resMu.Unlock()
				_ = e.db.UpdateSyncProgress(bg, run.ID, done, m, r)
			case <-stopTicker:
				return
			}
		}
	}()

	// Apps are independent of each other, so slow ones must not hold up the
	// rest. Concurrency is bounded and opt-in per ingester to stay within
	// store API rate limits.
	workers := 1
	if ci, ok := in.(ConcurrentIngester); ok {
		if n := ci.AppConcurrency(); n > 1 {
			workers = n
		}
	}
	if workers > len(apps) {
		workers = len(apps)
	}

	// cancelled by the first fatal error, so a bad credential stops the run
	// instead of repeating the same failure for every remaining app.
	appCtx, cancelApps := context.WithCancel(ctx)
	defer cancelApps()

	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for _, app := range apps {
		if appCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(app models.App) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if appCtx.Err() != nil {
				return
			}
			as := rc.Stats.app(app.ID, app.Name)
			t0 := time.Now()
			appID := app.ID
			log("info", &appID, "syncing %s (%s)", app.Name, app.StoreAppID)
			err := in.SyncApp(appCtx, rc, app)
			as.MS = time.Since(t0).Milliseconds()

			resMu.Lock()
			defer resMu.Unlock()
			if err != nil {
				if appCtx.Err() != nil {
					return
				}
				as.Errors++
				rc.Stats.Errors++
				failed++
				appErrs = append(appErrs, err)
				log("error", &appID, "%s: %v", app.Name, err)
				if isFatal(err) && fatal == nil {
					// A fatal error aborts the run; the app that triggered it
					// is not counted as processed.
					fatal = err
					cancelApps()
					return
				}
				// A non-fatal failure still counts as attempted: AppsDone
				// drives the progress bar, which must reach the total even
				// when some apps fail.
				run.AppsDone++
				return
			}
			_ = e.db.TouchAppSynced(bg, app.ID)
			run.AppsDone++
		}(app)
	}
	wg.Wait()
	close(stopTicker)
	resMu.Lock()
	done := run.AppsDone
	resMu.Unlock()
	pmu.Lock()
	_ = e.db.UpdateSyncProgress(bg, run.ID, done, rowsMetrics, rowsReviews)
	pmu.Unlock()

	switch {
	case ctx.Err() != nil:
		log("warn", nil, "run cancelled after %d/%d apps", run.AppsDone, len(apps))
		e.finish(run, models.SyncCancelled, nil, rc.Stats)
	case fatal != nil:
		e.finish(run, models.SyncFailed, fatal, rc.Stats)
	case len(apps) > 0 && failed == len(apps):
		e.finish(run, models.SyncFailed, fmt.Errorf("all %d apps failed: %s", failed, summarizeErrors(appErrs)), rc.Stats)
	default:
		if failed > 0 {
			log("warn", nil, "finished with %d app errors", failed)
		}
		e.salesStep(ctx, in, rc)
		log("info", nil, "run finished: %d metric rows, %d reviews", rowsMetrics, rowsReviews)
		e.finish(run, models.SyncSucceeded, nil, rc.Stats)
	}
}

func (e *Engine) finish(run *models.SyncRun, status models.SyncStatus, err error, stats *Stats) {
	var errMsg, statsJSON *string
	if err != nil {
		s := err.Error()
		errMsg = &s
	}
	if stats != nil {
		stats.mu.Lock()
		b, _ := json.Marshal(stats)
		stats.mu.Unlock()
		s := string(b)
		statsJSON = &s
	}
	if ferr := e.db.FinishSyncRun(context.Background(), run.ID, status, errMsg, statsJSON); ferr != nil {
		slog.Error("finish sync run", "run", run.ID, "err", ferr)
	}
	run.Status = status
}

func statusFor(ctx context.Context, err error) models.SyncStatus {
	if ctx.Err() != nil {
		return models.SyncCancelled
	}
	return models.SyncFailed
}

// FatalError wraps errors that should abort the whole run (auth/config).
type FatalError struct{ Err error }

func (f *FatalError) Error() string { return f.Err.Error() }
func (f *FatalError) Unwrap() error { return f.Err }

func isFatal(err error) bool {
	var f *FatalError
	return errors.As(err, &f)
}

// summarizeErrors turns a pile of per-app failures into one line worth showing
// on the runs list. When every app failed for the same reason — the usual case
// for a schema or credential problem — that reason IS the headline, so report
// it verbatim instead of the useless "all N apps failed".
func summarizeErrors(errs []error) string {
	if len(errs) == 0 {
		return "no error recorded"
	}
	counts := map[string]int{}
	order := []string{}
	for _, err := range errs {
		msg := firstLine(err.Error())
		if _, seen := counts[msg]; !seen {
			order = append(order, msg)
		}
		counts[msg]++
	}
	sort.SliceStable(order, func(i, j int) bool { return counts[order[i]] > counts[order[j]] })
	if len(order) == 1 {
		return order[0]
	}
	parts := make([]string, 0, 3)
	for _, msg := range order[:min(len(order), 2)] {
		parts = append(parts, fmt.Sprintf("%s (%d apps)", msg, counts[msg]))
	}
	if len(order) > 2 {
		parts = append(parts, fmt.Sprintf("and %d more distinct errors", len(order)-2))
	}
	return strings.Join(parts, "; ")
}

// firstLine keeps an error summary to its headline: per-app errors join several
// failures with newlines, which would otherwise wreck a single-line table cell.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func slogLevel(l string) slog.Level {
	switch l {
	case "error":
		return slog.LevelError
	case "warn":
		return slog.LevelWarn
	case "debug":
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// helpers shared by ingesters -----------------------------------------------

// MaxDay returns the later of two YYYY-MM-DD strings ("" counts as earliest).
func MaxDay(a, b string) string {
	if a > b {
		return a
	}
	return b
}

// MinDay returns the earlier of two YYYY-MM-DD strings, ignoring "".
func MinDay(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if a < b {
		return a
	}
	return b
}

// DeltaFrom computes the per-app start day: checkpoint − overlap, but never
// before rc.From's floor for delta runs when no checkpoint exists.
func DeltaFrom(rc *RunContext, checkpoint string) string {
	if rc.Mode == models.SyncFull || checkpoint == "" {
		if rc.Mode == models.SyncFull {
			return rc.From
		}
		// no checkpoint on a delta run: behave like a full run for this app
		return "2008-07-10"
	}
	t, err := time.Parse("2006-01-02", checkpoint)
	if err != nil {
		return rc.From
	}
	return t.AddDate(0, 0, -rc.OverlapDays).Format("2006-01-02")
}

// SuggestProduct attaches a suggestion for an unassigned app by exact
// normalised-name match. Never links.
func SuggestProduct(ctx context.Context, rc *RunContext, app *models.App) {
	if !rc.Suggest || app.ProductID != nil || app.SuggestedProductID != nil || app.IgnoredAt != nil {
		return
	}
	p, err := rc.DB.FindProductByNormalizedName(ctx, app.Name)
	if err != nil {
		return
	}
	_ = rc.DB.SetAppSuggestion(ctx, app.ID, &p.ID)
	rc.Log("info", &app.ID, "%s looks like product %q — confirm on the Products screen", app.Name, p.Name)
}

// salesStep imports sales reports (if the ingester supports them) and then
// refreshes exchange rates and reporting-currency proceeds. Never fails the run.
func (e *Engine) salesStep(ctx context.Context, in Ingester, rc *RunContext) {
	si, ok := in.(SalesIngester)
	if !ok || ctx.Err() != nil {
		return
	}
	t0 := time.Now()
	if err := si.SyncSales(ctx, rc); err != nil {
		rc.Log("warn", nil, "sales: %v", err)
	}
	if ctx.Err() == nil {
		e.fxStep(ctx, rc)
	}
	rc.Stats.mu.Lock()
	rc.Stats.Steps["sales"] += time.Since(t0).Milliseconds()
	rc.Stats.mu.Unlock()
}

// fxStep fetches the ECB rates sales still need and recomputes proceeds_rc.
func (e *Engine) fxStep(ctx context.Context, rc *RunContext) {
	cur, err := e.db.SalesCurrencies(ctx)
	if err != nil {
		rc.Log("warn", nil, "sales fx: %v", err)
		return
	}
	if len(cur) == 0 {
		return
	}
	rcur := strings.ToUpper(strings.TrimSpace(rc.Settings[settings.KeyReportingCurrency]))
	if rcur == "" {
		rcur = "EUR"
	}
	if e.FX != nil && rc.Settings[settings.KeyFXFetch] != "false" {
		since := ""
		for _, day := range cur {
			if since == "" || day < since {
				since = day
			}
		}
		latest, err := e.db.LatestFXDay(ctx)
		if err != nil {
			rc.Log("warn", nil, "sales fx: %v", err)
			return
		}
		// Rates already cover the oldest sale: only the recent tail is
		// missing (a week back so late ECB publications are picked up).
		if latest != "" {
			if l, err := time.Parse("2006-01-02", latest); err == nil {
				if tail := l.AddDate(0, 0, -7).Format("2006-01-02"); tail > since && e.hasRateOn(ctx, since) {
					since = tail
				}
			}
		}
		rates, err := e.FX(ctx, since, time.Now())
		if err != nil {
			rc.Log("warn", nil, "sales fx: rates not updated: %v", err)
		} else {
			conv := make([]store.FXRate, len(rates))
			for i, r := range rates {
				conv[i] = store.FXRate{Day: r.Day, Currency: r.Currency, Rate: r.Rate}
			}
			if _, err := e.db.UpsertFXRates(ctx, conv); err != nil {
				rc.Log("warn", nil, "sales fx: store rates: %v", err)
			}
		}
	}
	updated, missing, err := e.db.ApplyFXRates(ctx, rcur)
	if err != nil {
		rc.Log("warn", nil, "sales fx: convert: %v", err)
		return
	}
	if missing > 0 {
		rc.Log("warn", nil, "sales: %d of %d rows have no exchange rate into %s yet", missing, updated, rcur)
	}
}

// hasRateOn reports whether some stored rate is on or before day, i.e. the
// oldest sale can already be converted.
func (e *Engine) hasRateOn(ctx context.Context, day string) bool {
	n, err := e.db.CountFXRatesUpTo(ctx, day)
	return err == nil && n > 0
}
