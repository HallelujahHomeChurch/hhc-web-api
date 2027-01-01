package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

type BulletinCutoverInventory struct {
	Revisions          []string `json:"revisions"`
	Executions         []string `json:"executions"`
	TerminalExecutions []string `json:"terminalExecutions,omitempty"`
	RetiredRevisions   []string `json:"retiredRevisions,omitempty"`
}

// Only the private migration control can read the sanitized template. No
// inline credentials are accepted, and the original predecessor is immutable.
type BulletinCutoverCapture struct {
	Revision          string                   `json:"revision"`
	CandidateRevision string                   `json:"candidateRevision,omitempty"`
	RollbackRevision  string                   `json:"rollbackRevision,omitempty"`
	RollbackRevisions []string                 `json:"rollbackRevisions,omitempty"`
	Inventory         BulletinCutoverInventory `json:"inventory"`
	Snapshot          json.RawMessage          `json:"snapshot"`
	Recovery          *BulletinCutoverRecovery `json:"recovery,omitempty"`
	Attempts          []BulletinCutoverAttempt `json:"attempts,omitempty"`
	TakeoverFrom      string                   `json:"takeoverFrom,omitempty"`
	Observed          *BulletinCutoverObserved `json:"observed,omitempty"`
}

type BulletinCutoverPredecessor struct {
	Generation        string                 `json:"generation"`
	RollbackStarted   bool                   `json:"rollbackStarted"`
	FallbackProtected bool                   `json:"fallbackProtected"`
	TakeoverAllowed   bool                   `json:"takeoverAllowed"`
	Pending           BulletinCutoverRelease `json:"pending"`
	Release           BulletinCutoverRelease `json:"release"`
	Capture           BulletinCutoverCapture `json:"capture"`
}

var cutoverRevision = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)
var cutoverGeneration = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func validNames(names []string, emptyOK bool) bool {
	if names == nil || !emptyOK && len(names) == 0 || len(names) > 1000 {
		return false
	}
	seen := map[string]bool{}
	for _, name := range names {
		if strings.TrimSpace(name) == "" || len(name) > 256 || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}
func (i BulletinCutoverInventory) valid() bool {
	return validNames(i.Revisions, false) && validNames(i.Executions, true) && (i.TerminalExecutions == nil || validNames(i.TerminalExecutions, true)) && (i.RetiredRevisions == nil || validNames(i.RetiredRevisions, true))
}
func (i BulletinCutoverInventory) merge(other BulletinCutoverInventory) BulletinCutoverInventory {
	for _, v := range other.Revisions {
		if !slices.Contains(i.Revisions, v) {
			i.Revisions = append(i.Revisions, v)
		}
	}
	for _, v := range other.Executions {
		if !slices.Contains(i.Executions, v) {
			i.Executions = append(i.Executions, v)
		}
	}
	// Only live identities previously required by the transition need a
	// durable terminal receipt. Unrelated historical executions can age out.
	i.TerminalExecutions = slices.DeleteFunc(i.TerminalExecutions, func(name string) bool { return !slices.Contains(i.Executions, name) })
	for _, v := range other.TerminalExecutions {
		if slices.Contains(i.Executions, v) && !slices.Contains(i.TerminalExecutions, v) {
			i.TerminalExecutions = append(i.TerminalExecutions, v)
		}
	}
	for _, name := range other.RetiredRevisions {
		if slices.Contains(i.Revisions, name) && !slices.Contains(i.RetiredRevisions, name) {
			i.RetiredRevisions = append(i.RetiredRevisions, name)
		}
	}
	return i
}

type BulletinCutoverAttempt struct {
	Generation      string                 `json:"generation"`
	Revision        string                 `json:"revision"`
	Release         BulletinCutoverRelease `json:"release"`
	Verified        bool                   `json:"verified"`
	RecoveryStarted bool                   `json:"recoveryStarted,omitempty"`
}

type BulletinCutoverObservedRevision struct {
	Revision       string `json:"revision"`
	Image          string `json:"image"`
	RuntimeRelease string `json:"runtimeRelease"`
}
type BulletinCutoverObserved struct {
	Ready  BulletinCutoverObservedRevision `json:"ready"`
	Latest BulletinCutoverObservedRevision `json:"latest"`
}

func (o *BulletinCutoverObserved) matches(s bulletinCutoverState) bool {
	if o == nil {
		return false
	}
	for _, r := range []BulletinCutoverObservedRevision{o.Ready, o.Latest} {
		if r.Revision == s.capture.Revision && r.Image == s.fallback.API && (s.fallback.RuntimeRelease == "" || r.RuntimeRelease == s.fallback.RuntimeRelease) {
			continue
		}
		if !slices.ContainsFunc(priorBulletinAttempts(s), func(a BulletinCutoverAttempt) bool {
			return a.Revision == r.Revision && a.Release.API == r.Image && a.Release.RuntimeRelease == r.RuntimeRelease
		}) {
			return false
		}
	}
	return true
}

func priorBulletinAttempts(s bulletinCutoverState) []BulletinCutoverAttempt {
	if len(s.capture.Attempts) > 0 {
		return s.capture.Attempts
	}
	// An older bridge retained its current revision and known inventory.
	// Earlier suffixes from the same release attempt series remain unverified.
	attempts := []BulletinCutoverAttempt{{Generation: s.generation, Revision: s.capture.CandidateRevision, Release: *s.pending}}
	if pos := strings.LastIndex(s.capture.CandidateRevision, "--bulletin-"); pos >= 0 {
		prefix := s.capture.CandidateRevision[:strings.LastIndex(s.capture.CandidateRevision, "-")+1]
		for _, name := range s.capture.Inventory.Revisions {
			if name != s.capture.CandidateRevision && strings.HasPrefix(name, prefix) {
				attempts = append(attempts, BulletinCutoverAttempt{Generation: s.generation, Revision: name, Release: *s.pending})
			}
		}
	}
	return attempts
}

func compatibleBulletinRepair(s bulletinCutoverState, target BulletinCutoverRelease) bool {
	return !s.rollbackStarted && s.pending != nil && target.valid() && cutoverRuntimeRelease.MatchString(target.RuntimeRelease) &&
		target.Recognition == s.pending.Recognition && target.Update == s.pending.Update
}

type BulletinWatermarkJobIdentity struct {
	Image          string `json:"image"`
	RuntimeRelease string `json:"runtimeRelease"`
}

func (i *BulletinWatermarkJobIdentity) valid() bool {
	return i != nil && (i.Image == "" && i.RuntimeRelease == "" || cutoverImage.MatchString(i.Image) && cutoverRuntimeRelease.MatchString(i.RuntimeRelease))
}

type BulletinCutoverRecovery struct {
	Settings                   map[string]string             `json:"settings"`
	WatermarkStarted           bool                          `json:"watermarkStarted"`
	WatermarkRollbackAttempts  []string                      `json:"watermarkRollbackAttempts,omitempty"`
	WatermarkRollbackPending   bool                          `json:"watermarkRollbackPending,omitempty"`
	WatermarkForwardRevision   string                        `json:"watermarkForwardRevision,omitempty"`
	WatermarkRollbackCandidate string                        `json:"watermarkRollbackCandidate,omitempty"`
	WatermarkRecoveryIdentity  *BulletinWatermarkJobIdentity `json:"watermarkRecoveryIdentity,omitempty"`
	WatermarkRecoveryRevision  string                        `json:"watermarkRecoveryRevision,omitempty"`
}

var recoverySettingNames = []string{
	"CMS_LOCATIONS_ENABLED", "CMS_LOCATIONS_VERSION", "CMS_LOCATIONS_PREVIOUS_ENABLED", "CMS_LOCATIONS_PREVIOUS_VERSION",
	"CMS_PRIVATE_SERVICE_VERSIONS", "CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS", "CMS_DAPR_ENABLED", "CMS_DAPR_PREVIOUS_ENABLED",
	"PREVIOUS_WORKER_REVISION", "PREVIOUS_WORKER_IMAGE_REF", "PREVIOUS_WATERMARK_JOB_IMAGE_REF", "PREVIOUS_WATERMARK_JOB_RELEASE",
	"BULLETIN_WORKER_IDENTITY_ENABLED", "BULLETIN_WORKER_ASSET_AUTH", "BULLETIN_WATERMARK_PRIVACY_VERSION",
	"RUNTIME_CPU", "RUNTIME_MEMORY", "BULLETIN_EXTRACTOR_ASSET_AUDIENCE", "PDF_ROUTE_CHANGED",
}
var recoveryVersion = regexp.MustCompile(`^[a-f0-9]{32}$`)
var recoveryAttempt = regexp.MustCompile(`^[0-9]{1,30}-[0-9]{1,20}$`)
var recoveryScalar = regexp.MustCompile(`^[a-zA-Z0-9_.:/-]{0,256}$`)

func (r *BulletinCutoverRecovery) valid() bool {
	if r == nil || len(r.Settings) != len(recoverySettingNames) || len(r.WatermarkRollbackAttempts) > 1000 || !r.WatermarkStarted && len(r.WatermarkRollbackAttempts) != 0 || r.WatermarkRollbackPending && len(r.WatermarkRollbackAttempts) == 0 {
		return false
	}
	if (r.WatermarkRecoveryIdentity == nil) != (r.WatermarkRecoveryRevision == "") || r.WatermarkRecoveryIdentity != nil && (!r.WatermarkRecoveryIdentity.valid() || !cutoverRevision.MatchString(r.WatermarkRecoveryRevision) || !r.WatermarkStarted) || r.WatermarkRollbackPending && r.WatermarkRecoveryIdentity == nil {
		return false
	}
	if r.WatermarkForwardRevision != "" && !cutoverRevision.MatchString(r.WatermarkForwardRevision) ||
		r.WatermarkRollbackCandidate != "" && !cutoverRevision.MatchString(r.WatermarkRollbackCandidate) {
		return false
	}
	seen := map[string]bool{}
	for _, attempt := range r.WatermarkRollbackAttempts {
		if !recoveryAttempt.MatchString(attempt) || seen[attempt] {
			return false
		}
		seen[attempt] = true
	}
	for _, key := range recoverySettingNames {
		value, ok := r.Settings[key]
		if !ok || len(value) > 4096 || strings.ContainsAny(value, "\r\n") {
			return false
		}
		switch key {
		case "CMS_LOCATIONS_ENABLED", "CMS_LOCATIONS_PREVIOUS_ENABLED", "CMS_DAPR_ENABLED", "CMS_DAPR_PREVIOUS_ENABLED", "BULLETIN_WORKER_IDENTITY_ENABLED", "PDF_ROUTE_CHANGED":
			if value != "true" && value != "false" {
				return false
			}
		case "CMS_LOCATIONS_VERSION", "CMS_LOCATIONS_PREVIOUS_VERSION":
			if value != "" && !recoveryVersion.MatchString(value) {
				return false
			}
		case "CMS_PRIVATE_SERVICE_VERSIONS", "CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS":
			var versions map[string]string
			if json.Unmarshal([]byte(value), &versions) != nil || versions == nil {
				return false
			}
			for caller, version := range versions {
				if !slices.Contains([]string{"account", "operations", "engagement", "line", "gateway", "gatewayLive", "accountOutbound", "engagementOutbound", "operationsOutbound"}, caller) || !recoveryVersion.MatchString(version) {
					return false
				}
			}
		case "PREVIOUS_WATERMARK_JOB_RELEASE":
			if value != "" && !cutoverRuntimeRelease.MatchString(value) {
				return false
			}
		case "PREVIOUS_WORKER_REVISION":
			if value != "" && !cutoverRevision.MatchString(value) {
				return false
			}
		case "PREVIOUS_WORKER_IMAGE_REF", "PREVIOUS_WATERMARK_JOB_IMAGE_REF":
			if value != "" && !cutoverImage.MatchString(value) {
				return false
			}
		case "BULLETIN_WORKER_ASSET_AUTH":
			if value != "dapr" && value != "workload" {
				return false
			}
		default:
			if !recoveryScalar.MatchString(value) {
				return false
			}
		}
	}
	m := r.Settings
	return (m["PREVIOUS_WORKER_IMAGE_REF"] == "") == (m["PREVIOUS_WORKER_REVISION"] == "") &&
		(m["PREVIOUS_WATERMARK_JOB_IMAGE_REF"] == "") == (m["PREVIOUS_WATERMARK_JOB_RELEASE"] == "") &&
		(m["PREVIOUS_WORKER_IMAGE_REF"] != "" || m["PREVIOUS_WATERMARK_JOB_IMAGE_REF"] != "") &&
		(m["BULLETIN_WORKER_ASSET_AUTH"] != "workload" || m["BULLETIN_WORKER_IDENTITY_ENABLED"] == "true") &&
		m["RUNTIME_CPU"] != "" && m["RUNTIME_MEMORY"] != "" && m["BULLETIN_WATERMARK_PRIVACY_VERSION"] != ""
}

func (c BulletinCutoverCapture) valid() bool {
	if !cutoverRevision.MatchString(c.Revision) || c.CandidateRevision != "" && !cutoverRevision.MatchString(c.CandidateRevision) || c.RollbackRevision != "" && !cutoverRevision.MatchString(c.RollbackRevision) || !c.Inventory.valid() || c.Recovery != nil && !c.Recovery.valid() || !slices.Contains(c.Inventory.Revisions, c.Revision) || len(c.Snapshot) == 0 || len(c.Snapshot) > 128<<10 {
		return false
	}
	if len(c.Attempts) > 1000 || len(c.RollbackRevisions) > 1000 || c.TakeoverFrom != "" && !cutoverGeneration.MatchString(c.TakeoverFrom) {
		return false
	}
	seenRollback := map[string]bool{}
	for _, revision := range c.RollbackRevisions {
		if !cutoverRevision.MatchString(revision) || seenRollback[revision] {
			return false
		}
		seenRollback[revision] = true
	}
	seen := map[string]bool{}
	for _, a := range c.Attempts {
		if !cutoverRevision.MatchString(a.Revision) || !cutoverGeneration.MatchString(a.Generation) || !a.Release.valid() || seen[a.Revision] {
			return false
		}
		seen[a.Revision] = true
	}
	var snapshot struct {
		ID         string          `json:"id"`
		Identity   json.RawMessage `json:"identity"`
		Properties struct {
			Configuration struct {
				Secrets []struct {
					Value string `json:"value"`
				} `json:"secrets"`
				Registries []struct {
					Password string `json:"password"`
				} `json:"registries"`
			} `json:"configuration"`
			Template struct {
				Containers []struct {
					Image string                                    `json:"image"`
					Env   []struct{ Name, Value, SecretRef string } `json:"env"`
				} `json:"containers"`
			} `json:"template"`
		} `json:"properties"`
	}
	if json.Unmarshal(c.Snapshot, &snapshot) != nil || snapshot.ID == "" || len(snapshot.Identity) == 0 || len(snapshot.Properties.Template.Containers) != 1 || snapshot.Properties.Template.Containers[0].Image == "" {
		return false
	}
	for _, secret := range snapshot.Properties.Configuration.Secrets {
		if secret.Value != "" {
			return false
		}
	}
	for _, registry := range snapshot.Properties.Configuration.Registries {
		if registry.Password != "" {
			return false
		}
	}
	for _, env := range snapshot.Properties.Template.Containers[0].Env {
		name := strings.ToUpper(env.Name)
		if name == "" || env.Value != "" && (env.SecretRef != "" || name == "DATABASE_URL" || strings.HasSuffix(name, "_TOKEN") || strings.HasSuffix(name, "_KEY") || strings.HasSuffix(name, "_PASSWORD") || strings.HasSuffix(name, "_SECRET")) {
			return false
		}
	}
	return true
}

func ReadBulletinCutoverPredecessor(ctx context.Context, db *sql.DB, generation string, target BulletinCutoverRelease) (BulletinCutoverPredecessor, error) {
	var result BulletinCutoverPredecessor
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var exists, evidence bool
	if err = tx.QueryRowContext(ctx, `SELECT to_regclass('hhc_web.bulletin_cutover') IS NOT NULL, EXISTS(SELECT FROM information_schema.columns WHERE table_schema='hhc_web' AND table_name='bulletin_cutover' AND column_name='generation')`).Scan(&exists, &evidence); err != nil {
		return result, err
	}
	if !exists {
		return result, tx.Commit()
	}
	if !evidence {
		var idle bool
		if err = tx.QueryRowContext(ctx, `SELECT NOT paused AND active_release IS NULL AND pending_release IS NULL FROM hhc_web.bulletin_cutover WHERE singleton FOR UPDATE`).Scan(&idle); err != nil || !idle {
			return result, errors.New("legacy bulletin control has unresolved transition")
		}
		return result, tx.Commit()
	}
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return result, err
	}
	if !s.paused {
		return result, tx.Commit()
	}
	if s.pending == nil || s.fallback == nil || s.capture == nil || !s.capture.Recovery.valid() {
		return result, errors.New("no complete predecessor snapshot for this bulletin run")
	}
	same := strings.HasPrefix(s.generation, generation+"-") && *s.pending == target
	takeover := !same && compatibleBulletinRepair(s, target)
	if !same && !takeover {
		return result, errors.New("pending bulletin release requires its compatible protocol")
	}
	s.capture.Attempts = priorBulletinAttempts(s)
	result = BulletinCutoverPredecessor{Generation: s.generation, RollbackStarted: s.rollbackStarted, FallbackProtected: s.active != nil && cutoverRuntimeRelease.MatchString(s.active.RuntimeRelease), TakeoverAllowed: takeover, Pending: *s.pending, Release: *s.fallback, Capture: *s.capture}
	return result, tx.Commit()
}

func terminalCutoverExecution(status string) bool {
	switch status {
	case "Succeeded", "Failed", "Stopped", "Canceled", "Cancelled":
		return true
	}
	return false
}

func (p BulletinCutoverProof) fresh(s bulletinCutoverState, now time.Time, rollback bool) bool {
	return p.Generation == s.generation && rollback == s.rollbackStarted &&
		!p.StartedAt.Before(s.changedAt) && !p.ObservedAt.Before(p.StartedAt) &&
		p.ObservedAt.Sub(p.StartedAt) <= 3*time.Minute && !p.ObservedAt.After(now.Add(5*time.Second)) &&
		now.Sub(p.ObservedAt) <= 5*time.Minute && p.RollbackVerified == rollback
}
