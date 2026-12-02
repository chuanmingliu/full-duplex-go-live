package crm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chuanmingliu/golive/internal/tools"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chuanmingliu/golive/internal/jinja"
	"github.com/chuanmingliu/golive/internal/provider"
)

// Config is where the service keeps its data and how it reaches the things
// it works with.
type Config struct {
	LabelSpoolDir string
	VikingURL     string
	VikingAPIKey  string
	VikingKeysDir string
	LabelLLM      provider.LLM
	LabelModel    string
	// Dir holds everything: the event log, the templates, the rendered
	// prompts, the token. It is made, and kept, readable by its owner alone.
	Dir string
	// OriginatorURL is the call originator's address, and OriginatorEnv its
	// env file, which names the one number it will dial (ALLOWED_CALLEE).
	// That number is read each time a call is placed and never logged.
	OriginatorURL string
	OriginatorEnv string
	// GoliveURL is the phone line's golive: it is asked whether a call is in
	// progress before another is placed. Empty skips the question.
	GoliveURL string
	// QuoteAPIBase, when set, is the quotation service's address (up to and
	// including /intranet) and overrides the quote-api config's base_url: the
	// address is the deployment's, the rest of the config the business's.
	QuoteAPIBase string
	// SimulateQuoteLatency delays completed foreground revisions and comparisons.
	SimulateQuoteLatency bool
	// SkillsAdminTokenFile enables the same-origin Skills & tools editor.
	SkillsAdminTokenFile string
	// Location is the time zone a render's nowDateTime is written in.
	Location *time.Location
	Log      *slog.Logger
	// HTTP is used for the originator and golive; nil is a client with a
	// timeout long enough for a dial to be accepted.
	HTTP *http.Client
}

// Service is the running thing.
type Service struct {
	labelResults []memoryRevision
	labelJobs    labelJobs
	cfg          Config
	log          *slog.Logger
	events       *Log
	prompts      *Prompts
	configs      *Configs
	token        string

	// quoteClient reaches the quotation service (nil: a default).
	quoteClient     *http.Client
	quoteReplyDelay func() time.Duration // nil when latency simulation is off

	mu       sync.Mutex
	memory   map[string]*leadMemory
	leads    map[string]*Lead
	calls    []CallRecord // newest last
	dialing  bool
	greeting string
	// prefetches are the default quotations by call id (prefetch.go).
	prefetches map[string]*prefetched
	// prequotes are quotations priced ahead or kept, by selection (prequote.go).
	prequotes map[string]*prequoted
	// apiGate admits one inquiry to the business service at a time;
	// apiDemand counts callers' asks waiting for it, which go ahead of the
	// quotations priced ahead (prequote.go).
	apiGate                 chan struct{}
	apiDemand               atomic.Int32
	followDemand            atomic.Int32
	selectionWarms          map[string]*selectionWarmState
	selectionWarmWG         sync.WaitGroup
	selectionWarmClosed     bool
	selectionWarmFullLogged bool
}

const tokenFile = "api.token"

// greetingFile holds the default opening line: what a call opens with when
// the request gives neither greeting nor start.
const greetingFile = "greeting.txt"

// Greeting is the default opening line.
func (s *Service) Greeting() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.greeting
}

// SetGreeting changes it, for good.
func (s *Service) SetGreeting(line, by string) error {
	line = strings.TrimSpace(line)
	if line == "" || len([]rune(line)) > 300 {
		return fail(http.StatusUnprocessableEntity, "the opening line is one to three hundred characters")
	}
	if err := writeFileAtomic(filepath.Join(s.cfg.Dir, greetingFile), []byte(line+"\n")); err != nil {
		return err
	}
	if _, err := s.events.Append(Event{By: by, Type: "greeting.put", Note: fmt.Sprintf("%d characters", len([]rune(line)))}); err != nil {
		return err
	}
	s.mu.Lock()
	s.greeting = line
	s.mu.Unlock()
	s.log.Info("crm: default opening line set", "chars", len([]rune(line)), "by", by)
	return nil
}

func (s *Service) defaults() map[string]any {
	if g := s.Greeting(); g != "" {
		return map[string]any{"start": g}
	}
	return nil
}

// Open starts the service on its directory, replaying its log.
func Open(cfg Config) (*Service, error) {
	if cfg.Dir == "" {
		return nil, errors.New("crm: no data directory")
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 45 * time.Second}
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("crm: %w", err)
	}
	if err := os.Chmod(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("crm: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, registrationDir), 0700); err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, log: cfg.Log, leads: make(map[string]*Lead), memory: make(map[string]*leadMemory)}
	if cfg.SimulateQuoteLatency {
		s.quoteReplyDelay = randomQuoteReplyDelay
	}
	s.prompts = &Prompts{dir: cfg.Dir, templates: map[string][]*Template{}, parsed: map[string]*jinja.Template{}}
	s.configs = &Configs{dir: cfg.Dir, versions: map[string][]*ConfigVersion{}}
	events, torn, err := OpenLog(cfg.Dir, func(ev Event) error {
		if ev.Type == "lead.put" && ev.LeadRec != nil {
			s.leads[ev.LeadRec.ID] = ev.LeadRec
		}
		s.applyMemory(ev)
		s.prompts.apply(ev)
		s.configs.apply(ev)
		if ev.Type == "call.placed" && ev.Call != nil {
			s.calls = append(s.calls, *ev.Call)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.events, s.prompts.log, s.configs.log = events, events, events
	// The quotation rules start as placeholders, so that a quote can be asked
	// for before the business has put its own tables in; the service config
	// starts without a base URL, so quotes go to the rules until it has one.
	if _, err := s.configs.Get(QuoteRulesName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(QuoteRulesName, []byte(DefaultQuoteRules), "placeholder rules: every number is made up", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.HangupRulesName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.HangupRulesName, []byte(tools.DefaultHangupRules), "the cases the prompt already describes", "crm"); err != nil {
			return nil, err
		}
	}
	if _, err := s.configs.Get(QuotePlansName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(QuotePlansName, []byte(DefaultQuotePlans), "the standard motor plan and a basic one", "crm"); err != nil {
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.QuoteSpeechName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.QuoteSpeechName, []byte(tools.DefaultQuoteSpeech), "what is said around a quotation: prehook, posthook, the readout template", "crm"); err != nil {
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.SilenceReactionName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.SilenceReactionName, []byte(tools.DefaultSilenceReaction), "bounded reminders after a randomized quiet interval", "crm"); err != nil {
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.StreamingGuardName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.StreamingGuardName, []byte(tools.DefaultStreamingGuard), "literal rules for streamed model speech", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.TurnTakingName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.TurnTakingName, []byte(tools.DefaultTurnTaking), "caller phrases that ask for the floor", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.UserPromptName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.UserPromptName, []byte(tools.DefaultUserPrompt), "optional Jinja guidance for the current caller message", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.BackchannelServiceName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.BackchannelServiceName, []byte(tools.DefaultBackchannelService), "Listener acknowledgment prompt and enable switch", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.FillerServiceName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.FillerServiceName, []byte(tools.DefaultFillerService), "Turn opener prompt and enable switch", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(tools.OpenersName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(tools.OpenersName, []byte(tools.DefaultOpeners), "openers by scenario: what the assistant says at the pause, keyed by the caller's words", "crm"); err != nil {
			return nil, err
		}
	}
	if _, err := s.configs.Get(QuoteAPIName, 0); errors.Is(err, ErrNotFound) {
		if _, err := s.configs.Save(QuoteAPIName, []byte(DefaultQuoteAPI), "no base_url yet: quotes go to the rules", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if _, err := s.configs.Get(labelConfigName, 0); errors.Is(err, ErrNotFound) {
		task, err := labelTaskConfig(defaultLabelConfig)
		if err != nil {
			events.Close()
			return nil, err
		}
		if _, err := s.configs.Save(labelConfigName, task, "transcript labeling schema", "crm"); err != nil {
			events.Close()
			return nil, err
		}
	}
	if torn > 0 {
		s.log.Warn("crm: the log ended in a line that was never finished; it was cut off", "bytes", torn)
	}
	if data, err := os.ReadFile(filepath.Join(cfg.Dir, greetingFile)); err == nil {
		s.greeting = strings.TrimSpace(string(data))
	}
	if s.token, err = loadToken(filepath.Join(cfg.Dir, tokenFile)); err != nil {
		events.Close()
		return nil, err
	}
	s.startLabelJobs()
	s.log.Info("crm: open", "dir", cfg.Dir, "events", events.Seq(), "templates", len(s.prompts.templates), "calls", len(s.calls))
	return s, nil
}

// Quote prices a coverage selection under the quotation rules, and records
// that it did. The rules' simulate_delay_ms, when set, is waited out first:
// it stands in for a real rating service's time, so that the assistant's
// handling of a slow answer can be exercised.
func (s *Service) Quote(req QuoteRequest) (any, error) {
	return s.quote(req, nil)
}

func (s *Service) quote(req QuoteRequest, follow *selectionWarmSeed) (any, error) {
	if _, _, err := s.namedDefault(req); err != nil {
		return nil, err
	}
	readyPricing := s.currentReadyPricing()
	if req.Config == nil {
		req.Config = map[string]any{}
	}
	if req.Vars == nil {
		req.Vars = map[string]any{}
	}
	// The intake: no quotation on a plan with a must field missing.
	need, skipped, plan, planned := s.intake(req)
	if need != nil {
		return need, nil
	} else if len(skipped) > 0 {
		// The caller could not answer for these; they are left out of the
		// selection and named in the answer.
		for _, c := range skipped {
			delete(req.Config, c)
		}
		req.Skipped = append(req.Skipped, skipped...)
	}
	req.Strict = plan.Strict
	var heldAPI *QuoteAPI
	var heldVersion *ConfigVersion
	if follow != nil {
		if !s.selectionWarmCurrent(follow) {
			return nil, nil
		}
		key := selectionKey(req.Call, follow.pricing, plan, req.Config, req.Vars)
		if p, _ := s.prequoteFor(key, false); p != nil && usablePrequote(p) {
			return nil, nil
		}
		if api, version := s.quoteAPI(); api != nil {
			if fmt.Sprintf("api:%d", version.Version) != follow.pricing {
				return nil, nil
			}
			s.followDemand.Add(1)
			defer s.followDemand.Add(-1)
			if !s.takeSelectionAPITurn(follow) {
				return nil, nil
			}
			defer s.releaseAPITurn()
			heldAPI, heldVersion = api, version
		} else if follow.pricing != fmt.Sprintf("rules:%d", req.RulesVersion) {
			// An API seed cannot become a rules computation when its API
			// is disabled between the current-version check and this read.
			return nil, nil
		}
	}
	// The same selection on the same variables, priced already — ahead of
	// the ask, or for an earlier ask — is answered from the cache.
	var kept *prequoted
	if planned && req.Call != "" {
		pricing := s.pricingVersion(req)
		if follow != nil {
			pricing = follow.pricing
		}
		key := selectionKey(req.Call, pricing, plan, req.Config, req.Vars)
		var p *prequoted
		var claimed bool
		if follow == nil {
			p, claimed = s.prequoteFor(key, true)
		} else {
			p, claimed = s.claimSelectionPrequote(key, follow)
			if !claimed {
				return nil, nil
			}
		}
		for !claimed {
			select {
			case <-p.done:
			case <-time.After(60 * time.Second):
				return nil, errors.New("the quotation is still being worked out")
			}
			if p.err == nil && p.quote != nil && p.fresh() {
				s.log.Info("crm: quotation answered from the cache", "call", req.Call, "ahead", p.ahead, "priced_ms", p.took.Milliseconds(), "waited_ms", time.Since(p.started).Milliseconds())
				return markPrequoted(quoteWithSkipped(p.quote, req.Skipped), p, req.MemoryVersion), nil
			}
			// It failed for whoever asked first, or has expired; price it afresh.
			s.forgetPrequote(key, p)
			p, claimed = s.prequoteFor(key, true)
		}
		p.ahead = req.prequote
		kept = p
		defer func() {
			if kept.quote == nil {
				s.forgetPrequote(key, kept)
			}
			kept.took = time.Since(kept.started)
			close(kept.done)
		}()
	}
	q, err := s.priceClaimedQuote(req, follow, heldAPI, heldVersion)
	if err == nil {
		switch x := q.(type) {
		case *Quote:
			x.Selection = selectedConfig(req.Config)
		case *APIQuote:
			x.Selection = selectedConfig(req.Config)
		}
	}
	if kept != nil && err == nil {
		if _, isNeed := q.(*Need); !isNeed && q != nil {
			kept.quote = q
			kept.ready = s.completedReadyQuote(req.Call, kept.started, readyPricing, quoteWithSkipped(q, req.Skipped))
		}
	}
	return quoteWithSkipped(q, req.Skipped), err
}

// priceClaimedQuote dispatches after a cache claim. A follow-up keeps the
// pricing source named by its claim even if configuration changes meanwhile.
func (s *Service) priceClaimedQuote(req QuoteRequest, follow *selectionWarmSeed, heldAPI *QuoteAPI, heldVersion *ConfigVersion) (any, error) {
	if heldAPI != nil {
		if follow != nil && (heldVersion == nil || follow.pricing != fmt.Sprintf("api:%d", heldVersion.Version)) {
			return nil, nil
		}
		return s.quoteViaAPINow(heldAPI, heldVersion, req)
	}
	if follow != nil {
		if follow.pricing != fmt.Sprintf("rules:%d", req.RulesVersion) {
			return nil, nil
		}
		return s.quoteViaRules(req)
	}
	return s.quoteNow(req)
}

// selectedConfig is the selection with the declined coverages left out.
func selectedConfig(config map[string]any) map[string]any {
	out := map[string]any{}
	for c, v := range config {
		if selected(v) || (c == "车船税" && v == false) {
			out[c] = v
		}
	}
	return out
}

// quoteNow prices a request that passed the intake, by the service or the
// rules.
func (s *Service) quoteNow(req QuoteRequest) (any, error) {
	if api, v := s.quoteAPI(); api != nil {
		return s.quoteViaAPI(api, v, req)
	}
	return s.quoteViaRules(req)
}

// intake checks the request against the quote plan it runs on, and says
// which plan that was.
func (s *Service) intake(req QuoteRequest) (*Need, []string, QuotePlan, bool) {
	v, err := s.configs.Get(QuotePlansName, req.PlanVersion)
	if err != nil {
		return nil, nil, QuotePlan{}, false
	}
	plans, err := ParseQuotePlans(v.Body)
	if err != nil {
		return nil, nil, QuotePlan{}, false
	}
	name, plan := plans.plan(req.Vars)
	plan.NormalizeCoverages(req.Config)
	// A coverage declined ("0", "不要", false) is not in the selection.
	for c, v := range req.Config {
		if !selected(v) && !(plan.Strict && c == "车船税") {
			delete(req.Config, c)
		}
	}
	// Coverages outside the plan are not quoted; the quotation says so.
	var outside []string
	for c := range req.Config {
		inPlan := false
		for _, pc := range plan.Coverages {
			if pc == c {
				inPlan = true
				break
			}
		}
		if !plan.Strict && !inPlan && chosen(req.Config, c) {
			outside = append(outside, c)
		}
	}
	for _, c := range outside {
		delete(req.Config, c)
	}
	source := "rules"
	if api, _ := s.quoteAPI(); api != nil {
		source = "api"
	}
	need, skipped := plan.Check(name, source, req.Config, req.Vars)
	return need, append(skipped, outside...), plan, true
}

// quoteAPI is the service's config when it names a service to call.
func (s *Service) quoteAPI() (*QuoteAPI, *ConfigVersion) {
	v, err := s.configs.Get(QuoteAPIName, 0)
	if err != nil {
		return nil, nil
	}
	var api QuoteAPI
	if err := json.Unmarshal(v.Body, &api); err != nil {
		return nil, nil
	}
	if s.cfg.QuoteAPIBase != "" {
		api.BaseURL = s.cfg.QuoteAPIBase
	}
	if strings.TrimSpace(api.BaseURL) == "" {
		return nil, nil
	}
	return &api, v
}

// quoteViaAPI asks the business's quotation service and records the answer.
func (s *Service) quoteViaAPI(api *QuoteAPI, v *ConfigVersion, req QuoteRequest) (any, error) {
	// One inquiry at a time: the service answers "the latest quote for this
	// phone", so two in flight for the same vehicle read each other's result
	// (the 11:53 probe on 10-26: neighbours priced two at a time came back in
	// identical pairs). A caller's own ask goes next; the neighbours wait.
	waitBegan := time.Now()
	s.takeAPITurn(req.prequote)
	defer s.releaseAPITurn()
	s.log.Info("crm: quote gate acquired", "call", req.Call, "memory_version", req.MemoryVersion,
		"ahead", req.prequote, "waited_ms", time.Since(waitBegan).Milliseconds())
	return s.quoteViaAPINow(api, v, req)
}

func (s *Service) quoteViaAPINow(api *QuoteAPI, v *ConfigVersion, req QuoteRequest) (any, error) {
	began := time.Now()
	rec := &QuoteRecord{At: began, Call: req.Call, MemoryVersion: req.MemoryVersion, Source: "quote-api", APIVersion: v.Version, Prequote: req.prequote}
	for name, choice := range req.Config {
		if selected(choice) {
			rec.Coverages = append(rec.Coverages, name)
		}
	}
	sort.Strings(rec.Coverages)
	var timing quoteAPITiming
	q, _, err := api.quoteTimed(context.Background(), s.quoteClient, req, &timing)
	s.log.Info("crm: quote phases", append([]any{"call", req.Call, "memory_version", req.MemoryVersion,
		"ahead", req.prequote, "failed", err != nil}, timing.fields()...)...)
	rec.ComputeMS = time.Since(began).Milliseconds()
	if q != nil {
		rec.Total, rec.InsureFlowCode, rec.QuotePriceID = q.Total, q.InsureFlowCode, q.QuotePriceID
	}
	if err != nil {
		rec.Error = err.Error()
	}
	if _, lerr := s.events.Append(Event{By: "tool", Type: "quote.computed", Ref: req.Call, Quote: rec}); lerr != nil {
		s.log.Warn("crm: a quote was not recorded", "err", lerr)
	}
	s.log.Info("crm: quote via the service", "call", req.Call, "coverages", len(rec.Coverages), "total", rec.Total, "api", v.Version,
		"ms", rec.ComputeMS, "flow", rec.InsureFlowCode, "ahead", req.prequote, "err", rec.Error)
	if err != nil {
		return nil, err
	}
	return q, nil
}

// takeAPITurn waits for the business service to be free. A quotation priced
// ahead also waits until no caller's ask is waiting.
func (s *Service) takeAPITurn(ahead bool) {
	s.mu.Lock()
	if s.apiGate == nil {
		s.apiGate = make(chan struct{}, 1)
	}
	gate := s.apiGate
	s.mu.Unlock()
	if !ahead {
		s.apiDemand.Add(1)
		defer s.apiDemand.Add(-1)
		gate <- struct{}{}
		return
	}
	for {
		for s.apiDemand.Load() > 0 || s.followDemand.Load() > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		select {
		case gate <- struct{}{}:
			if s.apiDemand.Load() == 0 && s.followDemand.Load() == 0 {
				return
			}
			<-gate // a caller arrived meanwhile; let them through first
			time.Sleep(50 * time.Millisecond)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Service) releaseAPITurn() {
	s.mu.Lock()
	gate := s.apiGate
	s.mu.Unlock()
	<-gate
}

// quoteViaRules prices under the placeholder rules.
func (s *Service) quoteViaRules(req QuoteRequest) (*Quote, error) {
	began := time.Now()
	v, err := s.configs.Get(QuoteRulesName, req.RulesVersion)
	if err != nil {
		return nil, err
	}
	var rules QuoteRules
	if err := json.Unmarshal(v.Body, &rules); err != nil {
		return nil, fmt.Errorf("crm: the quote rules v%d are not readable: %w", v.Version, err)
	}
	if rules.SimulateDelayMS > 0 {
		time.Sleep(time.Duration(rules.SimulateDelayMS) * time.Millisecond)
	}
	q, err := rules.Compute(req)
	rec := &QuoteRecord{At: began, Call: req.Call, RulesVersion: v.Version, MemoryVersion: req.MemoryVersion, ComputeMS: time.Since(began).Milliseconds(), Source: "rules", Prequote: req.prequote}
	for name, choice := range req.Config {
		if b, ok := choice.(bool); ok && !b {
			continue
		}
		rec.Coverages = append(rec.Coverages, name)
	}
	sort.Strings(rec.Coverages)
	if err != nil {
		rec.Error = err.Error()
	} else {
		q.RulesVersion, q.RulesSHA, q.MemoryVersion = v.Version, v.SHA, req.MemoryVersion
		q.ComputedAt, q.ComputeMS = began, rec.ComputeMS
		rec.Total = q.Total
	}
	if _, lerr := s.events.Append(Event{By: "tool", Type: "quote.computed", Ref: req.Call, Quote: rec}); lerr != nil {
		s.log.Warn("crm: a quote was not recorded", "err", lerr)
	}
	s.log.Info("crm: quote", "call", req.Call, "coverages", len(rec.Coverages), "total", rec.Total, "rules", v.Version, "ms", rec.ComputeMS, "ahead", req.prequote, "err", rec.Error)
	return q, err
}

// Configs is the service's versioned configs.
func (s *Service) Configs() *Configs { return s.configs }

// Close finishes with the log.
func (s *Service) Close() error {
	s.stopLabelJobs()
	s.stopSelectionWarming()
	return s.events.Close()
}

// Prompts is the service's templates.
func (s *Service) Prompts() *Prompts { return s.prompts }

// loadToken reads the API token, making one the first time. It is a secret
// kept in a file only its owner can read, like a provider's key.
func loadToken(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(data)); len(token) >= 32 {
			return token, nil
		}
		return "", fmt.Errorf("crm: %s holds something too short to be a token; remove it and one will be made", path)
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("crm: %w", err)
	}
	token := hex.EncodeToString(raw)
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("crm: %w", err)
	}
	return token, nil
}

// --- placing a call ---

// CallRequest asks for a call on a rendered template.
type CallRequest struct {
	Template string          `json:"template"`
	Version  int             `json:"version"`
	Vars     json.RawMessage `json:"vars"`
	// Greeting is the opening line. Left empty it is the variable "start",
	// which is what such templates quote as the line the call opened with.
	Greeting string `json:"greeting"`
	Lead     string `json:"lead"`
	// DryRun renders and checks everything and stops short of dialling.
	DryRun bool `json:"dry_run"`
}

// CallResult is what came of it.
type CallResult struct {
	OK     bool   `json:"ok"`
	DryRun bool   `json:"dry_run,omitempty"`
	CallID string `json:"call_id,omitempty"`
	// Line says where the call went: the originator dials one locked number
	// whatever lead a call is for.
	Line     string    `json:"line"`
	Greeting string    `json:"greeting"`
	Render   *Rendered `json:"render"`
}

// apiError is a failure with the status it should be answered with.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func fail(status int, format string, args ...any) *apiError {
	return &apiError{status: status, msg: fmt.Sprintf(format, args...)}
}

var digits = regexp.MustCompile(`\+?\d{7,}`)

// hideNumbers takes anything that could be a phone number out of text that
// is about to be logged or returned.
func hideNumbers(s string) string { return digits.ReplaceAllString(s, "<number>") }

// Call renders the template and places the call.
func (s *Service) Call(ctx context.Context, req CallRequest, by string) (*CallResult, error) {
	vars, err := decodeVars(req.Vars)
	if err != nil {
		return nil, fail(http.StatusBadRequest, "%v", err)
	}
	now := time.Now().In(s.cfg.Location)
	r, err := s.renderWithMemory(req, vars, now)
	if err != nil {
		return nil, renderFailure(err)
	}
	greeting := req.Greeting
	if greeting == "" {
		if start, ok := vars["start"].(string); ok {
			greeting = start
		} else {
			greeting = s.Greeting()
		}
	}
	if greeting == "" {
		return nil, fail(http.StatusUnprocessableEntity, "no opening line: give greeting or start, or set the default with PUT /api/greeting")
	}
	res := &CallResult{Line: "the originator's locked line", Greeting: greeting, Render: r, DryRun: req.DryRun}
	if strings.TrimSpace(r.Instructions) == "" {
		return nil, fail(http.StatusUnprocessableEntity, "the template rendered to nothing")
	}
	if req.DryRun {
		res.OK = true
		return res, nil
	}

	// One call at a time: there is one line.
	s.mu.Lock()
	if s.dialing {
		s.mu.Unlock()
		return nil, fail(http.StatusConflict, "another call is being placed")
	}
	s.dialing = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.dialing = false; s.mu.Unlock() }()

	if busy, err := s.lineBusy(ctx); err != nil {
		return nil, fail(http.StatusServiceUnavailable, "golive on the phone line is not answering: %v", err)
	} else if busy {
		return nil, fail(http.StatusConflict, "a call is in progress on the line")
	}
	if err := s.prompts.Keep(r); err != nil {
		return nil, err
	}
	rec := CallRecord{At: now, Template: r.Template, Version: r.Version, Render: r.SHA, Chars: r.Chars,
		Vars: r.Supplied, Undefined: r.Undefined, GreetingChars: len([]rune(greeting)), Lead: req.Lead, MemorySeqs: r.MemorySeqs}
	callID, dialErr := s.dial(ctx, r, greeting)
	rec.CallID, rec.OK = callID, dialErr == nil
	if dialErr != nil {
		rec.Error = hideNumbers(dialErr.Error())
	}
	if _, err := s.events.Append(Event{At: now, By: by, Type: "call.placed", Ref: callID, Lead: req.Lead, Call: &rec}); err != nil {
		// The call may be ringing; say so rather than hide it behind the
		// failure to write it down.
		s.log.Error("crm: a call was placed and could not be recorded", "call", callID, "err", err)
		if dialErr == nil {
			return nil, fmt.Errorf("the call %s was placed, and recording it failed: %w", callID, err)
		}
	}
	s.mu.Lock()
	s.calls = append(s.calls, rec)
	s.mu.Unlock()
	if dialErr != nil {
		s.log.Warn("crm: the originator did not place the call", "template", r.Template, "version", r.Version, "render", r.SHA, "err", rec.Error)
		return nil, fail(http.StatusBadGateway, "the originator did not place the call: %s", rec.Error)
	}
	s.log.Info("crm: call placed", "call", callID, "template", r.Template, "version", r.Version, "render", r.SHA,
		"chars", r.Chars, "vars", len(r.Supplied), "undefined", len(r.Undefined), "by", by)
	// The default quotation is worked out while the phone rings.
	s.Prefetch(callID, vars)
	res.OK, res.CallID = true, callID
	return res, nil
}

func renderFailure(err error) error {
	var je *jinja.Error
	switch {
	case errors.Is(err, ErrNotFound):
		return fail(http.StatusNotFound, "no such template or version")
	case errors.As(err, &je):
		return fail(http.StatusUnprocessableEntity, "%v", err)
	}
	return err
}

// cachePhrases asks golive on the phone line to synthesize the openers
// config's phrases into its phrase cache, presenting this service's own
// token (golive holds it as tools_token_file). The answer is golive's, or
// why it was not asked.
func (s *Service) cachePhrases(ctx context.Context, includeProfile bool) map[string]any {
	if s.cfg.GoliveURL == "" {
		return map[string]any{"ok": false, "error": "no golive url configured"}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"openers": true, "include_profile_openers": includeProfile})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.cfg.GoliveURL, "/")+"/v1/phrases", bytes.NewReader(body))
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		s.log.Warn("crm: golive could not be asked to cache the openers", "err", err)
		return map[string]any{"ok": false, "error": "golive is not answering: " + err.Error()}
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil || out == nil {
		return map[string]any{"ok": false, "error": fmt.Sprintf("golive answered HTTP %d", resp.StatusCode)}
	}
	s.log.Info("crm: golive asked to cache the openers", "status", resp.StatusCode, "ok", out["ok"], "added", out["added"])
	return out
}

// lineBusy asks golive whether a call is in progress.
func (s *Service) lineBusy(ctx context.Context) (bool, error) {
	if s.cfg.GoliveURL == "" {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.cfg.GoliveURL, "/")+"/healthz", nil)
	if err != nil {
		return false, err
	}
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var health struct {
		Sessions int    `json:"sessions"`
		Status   string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&health); err != nil || resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("its health check answered %d", resp.StatusCode)
	}
	return health.Sessions > 0, nil
}

// lockedNumber reads the one number the originator will dial from its env
// file. It is returned to be sent and for nothing else.
func (s *Service) lockedNumber() (string, error) {
	data, err := os.ReadFile(s.cfg.OriginatorEnv)
	if err != nil {
		return "", fmt.Errorf("cannot read the originator's env file: %v", errors.Unwrap(err))
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ALLOWED_CALLEE="); ok {
			if v = strings.Trim(strings.TrimSpace(v), `"'`); v != "" {
				return v, nil
			}
		}
	}
	return "", errors.New("the originator's env file names no number to dial (ALLOWED_CALLEE)")
}

// dial hands the prompt and the opening line to the originator.
func (s *Service) dial(ctx context.Context, render *Rendered, greeting string) (string, error) {
	to, err := s.lockedNumber()
	if err != nil {
		return "", err
	}
	if len(render.MemorySeqs) > 0 && (render.memoryPhone == "" || to != render.memoryPhone) {
		return "", errors.New("the locked recipient does not match the memory owner")
	}
	body, err := json.Marshal(map[string]string{"to": to, "instructions": render.Instructions, "greeting": greeting})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.cfg.OriginatorURL, "/")+"/api/outbound/dial", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("the originator did not answer: %v", err)
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var answer struct {
		OK     bool   `json:"ok"`
		CallID string `json:"call_id"`
		Error  string `json:"error"`
	}
	_ = json.Unmarshal(text, &answer)
	if resp.StatusCode != http.StatusOK || !answer.OK || answer.CallID == "" {
		msg := answer.Error
		if msg == "" {
			msg = strings.TrimSpace(string(text))
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("it answered %d: %s", resp.StatusCode, msg)
	}
	return answer.CallID, nil
}

// Calls is the calls placed, newest first, at most n of them.
func (s *Service) Calls(n int) []CallRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CallRecord, 0, n)
	for i := len(s.calls) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, s.calls[i])
	}
	return out
}

// --- HTTP ---

//go:embed ui
var uiFiles embed.FS

// Handler is the service's API. Every request but the health check must
// carry the token: Authorization: Bearer <token>.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerLeadRoutes(mux)
	s.registerMemoryRoutes(mux)
	mux.HandleFunc("POST /api/label-schema/preview", s.authed(previewLabelSchema))
	mux.HandleFunc("POST /api/leads/{id}/labels", s.authed(s.labelTranscript))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "events": s.events.Seq(), "templates": len(s.prompts.List())})
	})
	mux.HandleFunc("GET /api/templates", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, http.StatusOK, map[string]any{"templates": s.prompts.List()})
		return nil
	}))
	mux.HandleFunc("GET /api/templates/{name}", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		version, _ := strconv.Atoi(r.URL.Query().Get("version"))
		t, err := s.prompts.Get(r.PathValue("name"), version)
		if err != nil {
			return renderFailure(err)
		}
		writeJSON(w, http.StatusOK, map[string]any{"template": t, "versions": s.prompts.Versions(t.Name)})
		return nil
	}))
	mux.HandleFunc("PUT /api/templates/{name}", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			return fail(http.StatusBadRequest, "the template could not be read")
		}
		body, note := string(raw), r.URL.Query().Get("note")
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var in struct {
				Body string `json:"body"`
				Note string `json:"note"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(http.StatusBadRequest, "send the template as text, or as JSON with a body")
			}
			body, note = in.Body, in.Note
		}
		t, err := s.prompts.Save(r.PathValue("name"), body, note, who(r))
		if err != nil {
			var je *jinja.Error
			if errors.As(err, &je) || strings.HasPrefix(err.Error(), "crm: a template") || strings.HasPrefix(err.Error(), "crm: the template") {
				return fail(http.StatusUnprocessableEntity, "%v", err)
			}
			return err
		}
		s.log.Info("crm: template saved", "template", t.Name, "version", t.Version, "sha", t.SHA, "chars", t.Chars, "by", who(r))
		writeJSON(w, http.StatusOK, map[string]any{"template": t})
		return nil
	}))
	mux.HandleFunc("GET /api/configs", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, http.StatusOK, map[string]any{"configs": s.configs.List()})
		return nil
	}))
	mux.HandleFunc("GET /api/configs/{name}", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		version, _ := strconv.Atoi(r.URL.Query().Get("version"))
		v, err := s.configs.Get(r.PathValue("name"), version)
		if err != nil {
			return renderFailure(err)
		}
		if v.Name == labelConfigName {
			v.Body, err = labelTaskConfig(v.Body)
			if err != nil {
				return err
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"config": v})
		return nil
	}))
	mux.HandleFunc("PUT /api/configs/{name}", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			return fail(http.StatusBadRequest, "the config could not be read")
		}
		if r.PathValue("name") == labelConfigName {
			s.labelJobs.taskMu.Lock()
			defer s.labelJobs.taskMu.Unlock()
			if prev := r.URL.Query().Get("previous_version"); prev != "" {
				curr, err := s.configs.Get(labelConfigName, 0)
				if err != nil {
					return err
				}
				if prev != strconv.Itoa(curr.Version) {
					return fail(409, "labeling task changed; reload before saving")
				}
			}
			raw, err = labelTaskConfig(raw)
			if err != nil {
				return fail(422, "%v", err)
			}
		}
		if r.PathValue("name") == QuotePlansName {
			if _, err := ParseQuotePlans(raw); err != nil {
				return fail(http.StatusBadRequest, "quote plans: %v", err)
			}
		}
		if r.PathValue("name") == tools.QuoteSpeechName {
			if _, err := tools.ParseQuoteSpeech(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.SilenceReactionName {
			if _, err := tools.ParseSilenceReaction(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.StreamingGuardName {
			if _, err := tools.ParseStreamingGuard(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.TurnTakingName {
			if _, err := tools.ParseTurnTaking(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.UserPromptName {
			if _, err := tools.ParseUserPrompt(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.BackchannelServiceName || r.PathValue("name") == tools.FillerServiceName {
			if _, err := tools.ParseBackchannelService(raw); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
		}
		if r.PathValue("name") == tools.OpenersName {
			if _, err := tools.ParseOpeners(raw); err != nil {
				return fail(http.StatusBadRequest, "openers: %v", err)
			}
		}
		if r.PathValue("name") == tools.HangupRulesName {
			if _, errs := tools.ParseHangupRules(raw); len(errs) > 0 {
				msgs := make([]string, 0, len(errs))
				for _, e := range errs {
					msgs = append(msgs, e.Error())
				}
				return fail(http.StatusBadRequest, "hangup rules: %s", strings.Join(msgs, "; "))
			}
		}
		if r.PathValue("name") == QuoteRulesName {
			var rules QuoteRules
			if err := json.Unmarshal(raw, &rules); err != nil || len(rules.Coverages) == 0 {
				return fail(http.StatusUnprocessableEntity, "the quote rules are a JSON object with coverages; see internal/crm/quote.go")
			}
		}
		if r.PathValue("name") == QuoteAPIName {
			var api QuoteAPI
			if err := json.Unmarshal(raw, &api); err != nil || len(api.Coverages) == 0 {
				return fail(http.StatusUnprocessableEntity, "the quote-api config is a JSON object with base_url and coverages; see internal/crm/quoteapi.go")
			}
		}
		v, err := s.configs.Save(r.PathValue("name"), raw, r.URL.Query().Get("note"), who(r))
		if err != nil {
			if strings.HasPrefix(err.Error(), "crm: a config") || strings.HasPrefix(err.Error(), "crm: the config") {
				return fail(http.StatusUnprocessableEntity, "%v", err)
			}
			return err
		}
		if v.Name == labelConfigName {
			if err := s.syncLabelSwitch(); err != nil {
				return err
			}
		}
		s.log.Info("crm: config saved", "config", v.Name, "version", v.Version, "sha", v.SHA, "by", who(r))
		out := map[string]any{"config": v}
		warmFiller := false
		if v.Name == tools.FillerServiceName {
			cfg, _ := tools.ParseBackchannelService(v.Body)
			warmFiller = cfg.Enabled
		}
		if v.Name == tools.OpenersName || warmFiller {
			// The owner clicked save: the phrases are synthesized into
			// golive's cache now, so the next turn that fits a scenario opens
			// with one at the pause (the owner, 11:27 on 10-27).
			out["cached"] = s.cachePhrases(r.Context(), warmFiller)
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	}))
	mux.HandleFunc("GET /api/quote/catalog", s.authed(s.handleMotorCatalog))
	mux.HandleFunc("GET /api/quote/selection-catalog", s.authed(s.handleSelectedCatalog))
	mux.HandleFunc("POST /api/tools/quote", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			return fail(http.StatusBadRequest, "the request could not be read")
		}
		req, err := quoteRequestFrom(s.normalizeQuoteEnvelope(raw))
		if err != nil {
			return fail(http.StatusBadRequest, "%v", err)
		}
		requestedDefault := len(req.Config) == 0 && len(req.Variants) == 0
		selectionTicket := s.beginSelectionQuote(req)
		if len(req.Variants) > 0 {
			// Several options at once: each priced over the plan, answered
			// as one comparison (compare.go).
			out, err := s.Compare(r.Context(), req)
			if err != nil {
				return fail(http.StatusUnprocessableEntity, "%v", err)
			}
			return s.writeQuoteReply(w, r, req, out, false)
		}
		if len(req.Config) == 0 {
			if named, ok, err := s.namedDefault(req); err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			} else if ok {
				req.Config, req.Vars = named.Config, named.Vars
				if len(req.Config) == 0 {
					return fail(http.StatusBadRequest, "named plan has no default selection")
				}
				req.PlanInMemory = true
			}
		}
		if len(req.Config) == 0 {
			// Nothing chosen: the default plan, worked out while the phone
			// rang (prefetch.go). The customer is asked for nothing.
			q, err := s.DefaultQuote(r.Context(), req.Call, nil, 60*time.Second)
			if err != nil {
				return fail(http.StatusUnprocessableEntity, "%v", err)
			}
			writeJSON(w, http.StatusOK, q)
			return nil
		}
		// A change with no plan in the working memory is a change to the
		// default plan: laid over the default selection (the 13:55 simulated
		// call of 10-26 priced the one changed coverage alone).
		if !req.PlanInMemory {
			base, err := s.defaultForRequest(req)
			if err != nil {
				return fail(http.StatusBadRequest, "%v", err)
			}
			if len(base) > 0 {
				merged := copyVars(base)
				for k, v := range req.Config {
					merged[k] = v
				}
				req.Config = merged
			}
		}
		// A second quotation: what the lead already knows is not asked again.
		for k, v := range s.LeadVars(req.Call) {
			if _, have := req.Vars[k]; !have {
				req.Vars[k] = v
			}
		}
		q, err := s.Quote(req)
		if err != nil {
			return fail(http.StatusUnprocessableEntity, "%v", err)
		}
		if requestedDefault {
			raw, _ := json.Marshal(q)
			var result map[string]any
			if json.Unmarshal(raw, &result) == nil && result["status"] == "quote" {
				result["default"] = true
				q = result
			}
		}
		s.scheduleSelectionWarming(req, q, selectionTicket)
		return s.writeQuoteReply(w, r, req, q, requestedDefault)
	}))
	mux.HandleFunc("POST /api/quote/prefetch", s.authed(s.handlePrefetch))
	mux.HandleFunc("GET /api/quote/ready", s.authed(s.handleQuoteReady))
	mux.HandleFunc("POST /api/render", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		var req CallRequest
		if err := readJSON(r, &req); err != nil {
			return err
		}
		vars, err := decodeVars(req.Vars)
		if err != nil {
			return fail(http.StatusBadRequest, "%v", err)
		}
		out, err := s.renderWithMemory(req, vars, time.Now().In(s.cfg.Location))
		if err != nil {
			return renderFailure(err)
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	}))
	mux.HandleFunc("POST /api/call", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		var req CallRequest
		if err := readJSON(r, &req); err != nil {
			return err
		}
		res, err := s.Call(r.Context(), req, who(r))
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, res)
		return nil
	}))
	mux.HandleFunc("GET /api/greeting", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, http.StatusOK, map[string]any{"greeting": s.Greeting()})
		return nil
	}))
	mux.HandleFunc("PUT /api/greeting", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			return fail(http.StatusBadRequest, "the line could not be read")
		}
		line := string(raw)
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var in struct {
				Greeting string `json:"greeting"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(http.StatusBadRequest, "send the line as text, or as JSON with greeting")
			}
			line = in.Greeting
		}
		if err := s.SetGreeting(line, who(r)); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"greeting": s.Greeting()})
		return nil
	}))
	mux.HandleFunc("GET /api/calls", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 500 {
			n = 50
		}
		writeJSON(w, http.StatusOK, map[string]any{"calls": s.Calls(n)})
		return nil
	}))
	mux.HandleFunc("GET /api/renders/{sha}", s.authed(func(w http.ResponseWriter, r *http.Request) error {
		text, err := s.prompts.Kept(r.PathValue("sha"))
		if err != nil {
			return fail(http.StatusNotFound, "no such rendered prompt")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, text)
		return nil
	}))
	if s.cfg.SkillsAdminTokenFile != "" {
		s.registerSkillsPanel(mux, skillsPanelBase)
	}
	// The panel: a page over this API, served from the copy built in. The
	// files are public; everything they ask for carries the token.
	if sub, err := fs.Sub(uiFiles, "ui"); err == nil {
		mux.Handle("GET /", http.FileServer(http.FS(sub)))
	}
	return s.logged(mux)
}

// who names the caller of a request for the audit trail: what it says it is,
// which is all there is to go on while there is one token.
func who(r *http.Request) string {
	if name := strings.TrimSpace(r.Header.Get("X-Operator")); name != "" && len(name) <= 64 {
		return name
	}
	return "api"
}

func (s *Service) authed(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(s.token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "send the token: Authorization: Bearer <token>"})
			return
		}
		if err := h(w, r); err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				writeJSON(w, ae.status, map[string]string{"error": ae.msg})
				return
			}
			s.log.Error("crm: request failed", "path", r.URL.Path, "err", hideNumbers(err.Error()))
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": hideNumbers(err.Error())})
		}
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }

// logged writes one line a request: what was asked and how it went, never
// what was in it.
func (s *Service) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		began := time.Now()
		next.ServeHTTP(sw, r)
		if r.URL.Path != "/healthz" {
			s.log.Info("crm: request", "method", r.Method, "path", r.URL.Path, "status", sw.status,
				"ms", time.Since(began).Milliseconds(), "from", r.RemoteAddr, "by", who(r))
		}
	})
}

func readJSON(r *http.Request, into any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(into); err != nil {
		return fail(http.StatusBadRequest, "the request is not the JSON this expects")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
