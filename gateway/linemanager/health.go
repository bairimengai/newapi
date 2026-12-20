package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

const nativeHealthOwner = "line_manager:"

// Final diagnostics and health commits must survive a client cancellation, but
// a broken database connection must not hold routing or recovery indefinitely.
func (m *Manager) healthTransaction(fn func(*gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

func healthKeys(channelID int, name string) []string {
	keys := []string{"channel:" + strconv.Itoa(channelID)}
	if name != "" {
		keys = append(keys, "model:"+strconv.Itoa(channelID)+":"+name)
	}
	return keys
}
func parseHealthKey(key string) (int, string, error) {
	parts := strings.SplitN(key, ":", 3)
	if len(parts) < 2 || (parts[0] != "channel" && parts[0] != "model") {
		return 0, "", errors.New("invalid health entity key")
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil || id < 1 || strconv.Itoa(id) != parts[1] {
		return 0, "", errors.New("invalid channel ID")
	}
	if parts[0] == "model" {
		if len(parts) != 3 || parts[2] == "" {
			return 0, "", errors.New("model name required")
		}
		if len(parts[2]) > 200 || strings.TrimSpace(parts[2]) != parts[2] {
			return 0, "", errors.New("invalid health model name")
		}
		return id, parts[2], nil
	}
	if len(parts) != 2 {
		return 0, "", errors.New("invalid channel key")
	}
	return id, "", nil
}

func healthRule(cfg Config, revision int64) healthkit.Rule {
	r := healthkit.DefaultRule()
	if revision < 1 {
		revision = 1
	}
	r.Version = revision
	r.WindowSeconds = cfg.Health.WindowSeconds
	r.MinSamples = cfg.Health.MinSamples
	r.MaxSamples = cfg.Health.MaxSamples
	if r.MaxSamples == 0 {
		r.MaxSamples = 100
		if r.MaxSamples < r.MinSamples {
			r.MaxSamples = r.MinSamples
		}
	}
	r.Comparison = cfg.Health.Comparison
	r.Threshold = cfg.Health.SuccessThreshold
	if r.Comparison == healthkit.FailureAtLeast {
		r.Threshold = cfg.Health.FailureThreshold
	}
	r.InstantFailure = cfg.Health.InstantFailure
	r.Action = cfg.Health.Action
	r.RecoveryAttempts = cfg.Recovery.Attempts
	// Preserve legacy health windows when loading an existing rule. Managed
	// probes supply their own single-confirmation requirement.
	r.RecoverySuccesses = max(1, min(cfg.Recovery.Successes, r.RecoveryAttempts))
	r.Consecutive = cfg.Recovery.Consecutive
	if cfg.Recovery.CooldownSeconds != nil {
		r.CooldownSeconds = *cfg.Recovery.CooldownSeconds
	}
	return r
}

func (m *Manager) initHealth() error {
	m.healthEntities = map[string]HealthEntity{}
	engine, err := healthkit.New(healthRule(m.snapshot.Config, m.snapshot.Revision))
	if err != nil {
		return err
	}
	states := []healthkit.State{}
	for _, record := range m.states {
		e := HealthEntity{Scope: record.Scope, LineID: record.LineID, Alias: record.Alias, ChannelID: record.ChannelID, Model: record.Model}
		if e.Scope == "" {
			e.Scope = "channel"
			if e.Model != "" {
				e.Scope = "model"
			}
		}
		if e.Key() != record.Key {
			return fmt.Errorf("health entity key mismatch")
		}
		m.healthEntities[record.Key] = e
		if record.Payload == "" {
			return fmt.Errorf("health state %s has no restorable payload", record.Key)
		}
		var state healthkit.State
		if err := common.UnmarshalJsonStr(string(record.Payload), &state); err != nil {
			return err
		}
		if state.Key != record.Key {
			return fmt.Errorf("health payload key mismatch")
		}
		states = append(states, state)
	}
	if err = engine.Restore(states); err != nil {
		return err
	}
	m.engine = engine
	if m.clustered() {
		return nil
	}
	// A restart cannot prove whether a reserved network call reached upstream.
	// Preserve all budget reservations and never replay these calls.
	if err = m.healthTransaction(func(tx *gorm.DB) error {
		if err := tx.Model(&ProbeAttempt{}).Where("status = ?", "reserved").Updates(map[string]any{"status": "interrupted", "reason": "process restarted before confirmed completion"}).Error; err != nil {
			return err
		}
		return tx.Model(&ProbeTask{}).Where("status = ?", "running").Updates(map[string]any{"status": "interrupted", "reason": "process restarted; unresolved reservations retained", "finished_at": time.Now().Unix()}).Error
	}); err != nil {
		return err
	}
	before := engine.SnapshotAll()
	events := engine.Tick(time.Now())
	if len(events) > 0 {
		if err = m.persistHealthLocked(engine.SnapshotAll(), events, "", ""); err != nil {
			_ = engine.Restore(before)
			return err
		}
	}
	return nil
}

func (r StateRecord) automaticallyDisabled() bool {
	if r.Status != string(healthkit.Disabled) {
		return false
	}
	var flags struct {
		Manual *bool `json:"manual"`
	}
	return common.UnmarshalJsonStr(string(r.Payload), &flags) == nil && flags.Manual != nil && !*flags.Manual
}

func (m *Manager) States() []StateRecord {
	if m.clustered() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var records []StateRecord
		if err := m.db.WithContext(ctx).Order("scope, channel_id, model").Find(&records).Error; err != nil {
			common.SysError("line shared states: " + err.Error())
			return nil
		}
		m.mu.RLock()
		defer m.mu.RUnlock()
		for i := range records {
			entity := HealthEntity{Scope: records[i].Scope, LineID: records[i].LineID, Alias: records[i].Alias, ChannelID: records[i].ChannelID, Model: records[i].Model}
			records[i].AutoDisabled = records[i].automaticallyDisabled()
			records[i].EffectiveMinSamples = m.snapshot.Config.policyForEntity(entity).Health.MinSamples
		}
		return records
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]StateRecord, 0, len(m.states))
	for _, record := range m.states {
		record.AutoDisabled = record.automaticallyDisabled()
		if entity, err := m.entityLocked(record.Key); err == nil {
			record.EffectiveMinSamples = m.snapshot.Config.policyForEntity(entity).Health.MinSamples
		}
		result = append(result, record)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
	return result
}

// persistHealthLocked commits the state and durable mail outbox together. The
// caller holds m.mu and restores its Engine checkpoint if this transaction fails.
func (m *Manager) persistHealthLocked(states []healthkit.State, events []healthkit.Event, requestID, reason string) error {
	return m.commitHealthLocked(states, events, requestID, reason, nil)
}

func (m *Manager) commitHealthLocked(states []healthkit.State, events []healthkit.Event, requestID, reason string, save func(*gorm.DB) error) error {
	batch, err := m.prepareHealthLocked(states, events, requestID, reason)
	if err != nil {
		return err
	}
	if err := m.writeHealth(batch, save); err != nil {
		return err
	}
	m.publishRecordsLocked(batch.records)
	return nil
}

// Build the complete write from one committed view. The SQL transaction never
// needs to consult mutable maps while another channel publishes its results.
type healthBatch struct {
	records   []StateRecord
	windows   map[string]HealthWindow
	incidents []Incident
}

func (m *Manager) prepareHealthLocked(states []healthkit.State, events []healthkit.Event, requestID, reason string) (*healthBatch, error) {
	batch := &healthBatch{records: make([]StateRecord, 0, len(states)), windows: make(map[string]HealthWindow)}
	now := time.Now()
	for _, state := range states {
		entity, err := m.entityLocked(state.Key)
		if err != nil {
			return nil, err
		}
		payload, err := common.Marshal(state)
		if err != nil {
			return nil, err
		}
		record := m.states[state.Key]
		if record.Payload != "" && record.Epoch != state.Epoch {
			batch.windows[state.Key] = HealthWindow{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d", record.Key, record.Epoch)))), Key: record.Key, Epoch: record.Epoch, ArchivedAt: now.Unix(), Payload: record.Payload}
		}
		record.Key = state.Key
		record.ChannelID = entity.ChannelID
		record.Model = entity.Model
		record.Scope = entity.Scope
		record.LineID = entity.LineID
		record.Alias = entity.Alias
		record.Status = string(state.Phase)
		record.Epoch = state.Epoch
		record.Samples = state.ValidSamples()
		record.Failures = state.Failures
		record.SuccessRate = state.SuccessRate()
		record.UpdatedAt = now.Unix()
		record.Payload = LargeText(payload)
		record.ForceUntil = 0
		if !state.ForcedUntil.IsZero() {
			record.ForceUntil = state.ForcedUntil.Unix()
		}
		if reason != "" {
			record.Reason = reason
		}
		for _, event := range events {
			if event.Key == state.Key {
				record.Reason = event.Kind + ": " + event.Reason
				if reason != "" {
					record.Reason += "; " + reason
				}
				if event.After == healthkit.Disabled || event.After == healthkit.Deprioritized {
					record.NextProbe = now.Add(time.Duration(state.Rule.CooldownSeconds) * time.Second).Unix()
				} else {
					record.NextProbe = 0
				}
				if event.Kind == "probe_requested" {
					record.NextProbe = -1
				}
			}
		}
		batch.records = append(batch.records, record)
	}
	for _, event := range events {
		entity, err := m.entityLocked(event.Key)
		if err != nil {
			return nil, err
		}
		detail, err := common.Marshal(healthIncidentDetail{Entity: entity, Event: event, Affected: affectedRoutes(m.snapshot.Config, event.Key), Recovery: m.snapshot.Config.policyForEntity(entity).Recovery, ResponseBoundary: "此处置影响后续候选选择；已写给调用方的响应不得重试或拼接第二份回答。是否实际切换以及是否救回，以同请求的切换事件和最终日志为准。"})
		if err != nil {
			return nil, err
		}
		incident := Incident{CreatedAt: now.Unix(), Kind: event.Kind, Key: event.Key, RequestID: requestID, Detail: LargeText(detail), Delivery: "disabled", NextAttempt: now.Unix()}
		if err := prepareIncident(&incident, m.snapshot.Config.Notifications); err != nil {
			return nil, err
		}
		batch.incidents = append(batch.incidents, incident)
	}
	return batch, nil
}

func (m *Manager) writeHealth(batch *healthBatch, save func(*gorm.DB) error) error {
	return m.healthTransaction(func(tx *gorm.DB) error {
		if m.clustered() {
			if err := fenceLease(tx, m.cluster.healthFence); err != nil {
				return err
			}
		}
		if save != nil {
			if err := save(tx); err != nil {
				return err
			}
		}
		for i := range batch.records {
			if window, ok := batch.windows[batch.records[i].Key]; ok {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&window).Error; err != nil {
					return err
				}
			}
			if err := tx.Save(&batch.records[i]).Error; err != nil {
				return err
			}
		}
		for i := range batch.incidents {
			if err := tx.Create(&batch.incidents[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// Callers protect the selected windows with beginObservation or
// beginHealthChange. Routing can use the last committed state throughout SQL.
func (m *Manager) persistStagedHealth(states []healthkit.State, events []healthkit.Event, sources map[string]string, publish func()) error {
	m.mu.RLock()
	batch, err := m.prepareHealthLocked(states, events, "", "")
	m.mu.RUnlock()
	if err != nil {
		return err
	}
	for i, event := range events {
		if event.Kind == "automatic_penalty" {
			batch.incidents[i].RequestID = sources[event.Key]
		}
	}
	if err := m.writeHealth(batch, nil); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	publish()
	m.publishRecordsLocked(batch.records)
	return nil
}

func (m *Manager) currentHealthEpochLocked(entity HealthEntity) (uint64, bool) {
	key := entity.Key()
	record, ok := m.states[key]
	if !ok {
		return 0, false
	}
	rule := policyRule(m.snapshot.Config.policyForEntity(entity))
	rule.Version = m.snapshot.Config.entityPolicyVersion(entity)
	epoch, ready := m.engine.CurrentEpoch(key, rule)
	return epoch, ready && record.Epoch == epoch
}

func (m *Manager) ensureHealthLocked(keys []string, now time.Time) error {
	pending := make([]string, 0, len(keys))
	for _, key := range keys {
		entity, err := m.entityLocked(key)
		if err != nil {
			return err
		}
		if _, ready := m.currentHealthEpochLocked(entity); !ready {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	staged, publish := m.engine.Stage(pending)
	changed := []healthkit.State{}
	events := []healthkit.Event{}
	for _, key := range pending {
		entity, err := m.entityLocked(key)
		if err != nil {
			return err
		}
		rule := policyRule(m.snapshot.Config.policyForEntity(entity))
		rule.Version = m.snapshot.Config.entityPolicyVersion(entity)
		if err := staged.Configure(key, rule, now); err != nil {
			return err
		}
		state := staged.Snapshot(key)
		if !state.Complete {
			var event *healthkit.Event
			state, event = staged.RestartEpoch(key, now)
			events = append(events, *event)
		}
		changed = append(changed, state)
	}
	if err := m.persistHealthLocked(changed, events, "", ""); err != nil {
		for _, key := range pending {
			m.engine.SetComplete(key, false)
		}
		return err
	}
	publish()
	return nil
}

// Only standalone gateways can trust their local committed view. The cluster
// path must refresh shared health under the existing fenced lease.
func (m *Manager) cachedEpochs(target routekit.Target) (map[string]uint64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entities := m.snapshot.Config.HealthEntities(target)
	result := make(map[string]uint64, len(entities))
	for _, entity := range entities {
		epoch, ready := m.currentHealthEpochLocked(entity)
		if !ready {
			return nil, false
		}
		result[entity.Key()] = epoch
	}
	return result, true
}

func (m *Manager) Epochs(target routekit.Target) map[string]uint64 {
	if err := m.expireForcedKeys(m.targetHealthKeys(target)); err != nil {
		common.SysError("line manager force expiry: " + err.Error())
		return map[string]uint64{}
	}
	if !m.clustered() {
		if epochs, ready := m.cachedEpochs(target); ready {
			return epochs
		}
	}
	end, err := m.beginHealthChange()
	if err != nil {
		return map[string]uint64{}
	}
	defer end()
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := []string{}
	for _, entity := range m.snapshot.Config.HealthEntities(target) {
		m.healthEntities[entity.Key()] = entity
		keys = append(keys, entity.Key())
	}
	if err := m.ensureHealthLocked(keys, time.Now()); err != nil {
		common.SysError("line manager health snapshot: " + err.Error())
		return map[string]uint64{}
	}
	result := map[string]uint64{}
	for _, key := range keys {
		result[key] = m.states[key].Epoch
	}
	return result
}

func (m *Manager) EligibleState(target routekit.Target) bool {
	keys := m.targetHealthKeys(target)
	if m.clustered() {
		records, err := m.sharedStates(keys)
		if err != nil {
			return false
		}
		for _, record := range records {
			if record.Status == string(healthkit.Forced) && record.ForceUntil > 0 && record.ForceUntil <= time.Now().Unix() {
				if err := m.tickHealth(time.Now()); err != nil {
					return false
				}
				records, err = m.sharedStates(keys)
				if err != nil {
					return false
				}
				break
			}
		}
		for _, record := range records {
			if record.Status == string(healthkit.Disabled) {
				return false
			}
		}
		return true
	}
	if err := m.expireForcedKeys(keys); err != nil {
		return false
	}
	return m.committedEligible(keys)
}

func (m *Manager) eligibleForRelay(target routekit.Target) bool {
	if m.writers == nil {
		return m.EligibleState(target)
	}
	// An expired force becomes available. It cannot override a disabled
	// ancestor. The writer/timer persists expiry before using the new epoch.
	return m.committedEligible(m.targetHealthKeys(target))
}

func (m *Manager) committedEligible(keys []string) bool {
	lock := m.relayLock()
	lock.RLock()
	defer lock.RUnlock()
	for _, key := range keys {
		if m.states[key].Status == string(healthkit.Disabled) {
			return false
		}
	}
	return true
}
func (m *Manager) Deprioritized(target routekit.Target) bool {
	keys := m.targetHealthKeys(target)
	if m.clustered() {
		records, err := m.sharedStates(keys)
		if err != nil {
			return true
		}
		for _, record := range records {
			if record.Status == string(healthkit.Deprioritized) {
				return true
			}
		}
		return false
	}
	lock := m.relayLock()
	lock.RLock()
	defer lock.RUnlock()
	for _, key := range keys {
		if m.states[key].Status == string(healthkit.Deprioritized) {
			return true
		}
	}
	return false
}

var errAutoEnableSkipped = errors.New("target no longer eligible for automatic-disable release")

func (m *Manager) Action(key, action string, duration int, reason string) error {
	return m.applyHealthAction(key, action, duration, reason, 0)
}

func (m *Manager) applyHealthAction(key, action string, duration int, reason string, expectedEpoch uint64) error {
	end, err := m.beginHealthChange()
	if err != nil {
		return err
	}
	defer end()
	m.mu.RLock()
	entity, err := m.entityLocked(key)
	m.mu.RUnlock()
	if err != nil {
		return err
	}
	if duration < 0 || duration > 7*24*3600 {
		return errors.New("force duration must be 0..604800 seconds")
	}
	nativeManual := false
	if entity.ChannelID > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		nativeChannel := &model.Channel{}
		err := model.DB.WithContext(ctx).First(nativeChannel, "id = ?", entity.ChannelID).Error
		cancel()
		if err != nil {
			return err
		}
		nativeManual = nativeChannel.Status == common.ChannelStatusManuallyDisabled
	}
	m.mu.Lock()
	if action == "enable_auto" || action == "probe_auto" || action == "probe_disabled" {
		if record, ok := m.states[key]; !ok || record.Epoch != expectedEpoch || record.Status != string(healthkit.Disabled) {
			m.mu.Unlock()
			return errAutoEnableSkipped
		}
	}
	if err = m.ensureHealthLocked([]string{key}, time.Now()); err != nil {
		m.mu.Unlock()
		return err
	}
	before := m.engine.SnapshotAll()
	now := time.Now()
	var state healthkit.State
	var event *healthkit.Event
	switch action {
	case "probe", "probe_auto", "probe_disabled":
		state = m.engine.Snapshot(key)
		if action == "probe_auto" && (nativeManual || state.Manual || state.Phase != healthkit.Disabled || state.Epoch != expectedEpoch) {
			m.mu.Unlock()
			return errAutoEnableSkipped
		}
		if action == "probe_disabled" && (state.Phase != healthkit.Disabled || state.Epoch != expectedEpoch) {
			m.mu.Unlock()
			return errAutoEnableSkipped
		}
		if nativeManual && !state.Manual && action != "probe_disabled" {
			m.mu.Unlock()
			return errors.New("manually disabled entity cannot be automatically probed for recovery")
		}
		if state.Phase != healthkit.Disabled && state.Phase != healthkit.Deprioritized {
			m.mu.Unlock()
			return errors.New("recovery probe requires a disabled or deprioritized entity")
		}
		event = &healthkit.Event{Key: key, Kind: "probe_requested", Before: state.Phase, After: state.Phase, Epoch: state.Epoch, At: now, Reason: "manual probe requested; bypass automatic schedule and cooldown, preserve native restrictions", Rule: state.Rule, Successes: state.Successes, Failures: state.Failures, ValidSamples: state.ValidSamples()}
	case "disable", "disable_selected":
		if action == "disable_selected" {
			current := m.engine.Snapshot(key)
			if expectedEpoch == 0 || current.Epoch != expectedEpoch || current.Manual {
				m.mu.Unlock()
				return errAutoEnableSkipped
			}
		}
		state, event = m.engine.Disable(key, true, now)
	case "enable_auto":
		current := m.engine.Snapshot(key)
		if nativeManual || current.Manual || current.Phase != healthkit.Disabled || current.Epoch != expectedEpoch {
			m.mu.Unlock()
			return errAutoEnableSkipped
		}
		state, event = m.engine.Enable(key, now)
	case "enable":
		state, event = m.engine.Enable(key, now)
	case "force":
		until := time.Time{}
		if duration > 0 {
			until = now.Add(time.Duration(duration) * time.Second)
		}
		state, event = m.engine.Force(key, until, now)
		if event == nil && state.Manual {
			m.mu.Unlock()
			return errors.New("manually disabled entity must be explicitly enabled before forcing")
		}
	case "cancel_force":
		state, event = m.engine.CancelForce(key, now)
	default:
		m.mu.Unlock()
		return errors.New("unsupported health action")
	}
	events := []healthkit.Event{}
	if event != nil {
		events = append(events, *event)
	}
	err = m.persistHealthLocked([]healthkit.State{state}, events, "", reason)
	if err != nil {
		_ = m.engine.Restore(before)
	}
	m.mu.Unlock()
	if err == nil {
		m.syncNativeHealth(state, action == "enable")
	}
	return err
}

func attemptOutcome(a Attempt) healthkit.Outcome {
	switch healthkit.Outcome(a.Quality) {
	case healthkit.Success, healthkit.Failure, healthkit.Unknown, healthkit.Cancelled, healthkit.CallerError:
		return healthkit.Outcome(a.Quality)
	}
	if a.Success {
		return healthkit.Success
	}
	if a.Status == 499 || strings.Contains(strings.ToLower(a.ErrorCode), "cancel") {
		return healthkit.Cancelled
	}
	if a.Status == 400 || a.Status == 401 || a.Status == 403 || a.Status == 402 {
		return healthkit.CallerError
	}
	if a.Status == 429 || a.Status >= 500 || a.Error != "" {
		return healthkit.Failure
	}
	return healthkit.Unknown
}
func aggregateOutcomes(attempts []Attempt, scope string) map[string]healthkit.Outcome {
	result := map[string]healthkit.Outcome{}
	// A rescued entity succeeds once; a known failure dominates unknown evidence.
	rank := map[healthkit.Outcome]int{healthkit.Success: 5, healthkit.Failure: 4, healthkit.Unknown: 3, healthkit.Cancelled: 2, healthkit.CallerError: 1}
	for _, attempt := range attempts {
		if attempt.ChannelID < 1 {
			continue
		}
		outcome := attemptOutcome(attempt)
		for _, key := range healthKeys(attempt.ChannelID, attempt.Model) {
			if strings.HasPrefix(key, "channel:") && scope == "model" {
				continue
			}
			if strings.HasPrefix(key, "model:") && scope == "channel" {
				continue
			}
			if rank[outcome] > rank[result[key]] {
				result[key] = outcome
			}
		}
	}
	return result
}

// A retry chain can touch several channels. Acquire a bounded set of locks
// in the same order regardless of the order in which those attempts ran.
// Clustered gateways still use the database lease and its generation fence.
func (m *Manager) beginObservation(attempts []Attempt) (func(), error) {
	if m.clustered() {
		return m.beginHealthChange()
	}
	var slots []int
	for _, attempt := range attempts {
		if attempt.ChannelID > 0 {
			slots = append(slots, attempt.ChannelID%len(m.channelWrites))
		}
	}
	slices.Sort(slots)
	slots = slices.Compact(slots)
	for _, slot := range slots {
		m.channelWrites[slot].Lock()
	}
	m.healthChanges.RLock()
	return func() {
		m.healthChanges.RUnlock()
		for _, slot := range slots {
			m.channelWrites[slot].Unlock()
		}
	}, nil
}

func observationOutcomes(attempts []Attempt, epochs map[string]uint64, cfg Config) map[string]entityObservation {
	outcomes := map[string]entityObservation{}
	rank := map[healthkit.Outcome]int{healthkit.Success: 5, healthkit.Failure: 4, healthkit.Unknown: 3, healthkit.Cancelled: 2, healthkit.CallerError: 1}
	for _, attempt := range attempts {
		if attempt.ChannelID < 1 || (attempt.Phase != "" && attempt.Phase != "completed") {
			continue
		}
		for _, entity := range cfg.HealthEntities(routekit.Target{LineID: attempt.LineID, Alias: attempt.Alias, ChannelID: attempt.ChannelID, Model: attempt.Model}) {
			if !cfg.observesEntity(entity) {
				continue
			}
			policy := cfg.policyForEntity(entity)
			if (entity.Scope == "channel" && policy.Health.Scope == "model") || (entity.Scope == "model" && policy.Health.Scope == "channel") {
				continue
			}
			outcome := attemptOutcome(attempt)
			if attempt.Evidence != nil {
				outcome = healthkit.Assess(ProtocolQualityForKind(attempt.Protocol, qualityRule(policy.Quality)), *attempt.Evidence).Outcome
			} else if cfg.Policies.Enabled && (entity.Scope == "channel" || entity.Scope == "model") {
				// A local short/empty-output verdict is not proof of a global fault.
				outcome = healthkit.Unknown
				if attempt.Success {
					outcome = healthkit.Success
				}
			}
			key := entity.Key()
			if epochs[key] != 0 && rank[outcome] > rank[outcomes[key].outcome] {
				outcomes[key] = entityObservation{entity: entity, version: policyVersion(policy), epoch: epochs[key], outcome: outcome}
			}
		}
	}
	return outcomes
}

type requestObservation struct {
	requestID string
	attempts  []Attempt
	epochs    map[string]uint64
	config    Config
}

type observationBatch struct {
	requests []requestObservation
	done     chan struct{}
}

func (m *Manager) ObserveRequest(requestID string, attempts []Attempt, epochs map[string]uint64, cfg Config) {
	if len(attempts) == 0 || len(epochs) == 0 {
		return
	}
	request := requestObservation{requestID, attempts, epochs, cfg}
	var batch *observationBatch
	var modelKey string
	// Only share a commit when all requests target one standalone model window.
	if !m.clustered() && !cfg.Policies.Enabled && len(attempts) == 1 && attempts[0].ChannelID > 0 && attempts[0].Model != "" {
		modelKey = HealthEntity{Scope: "model", ChannelID: attempts[0].ChannelID, Model: attempts[0].Model}.Key()
		m.pendingMu.Lock()
		if pending := m.pendingHealth[modelKey]; pending != nil && len(pending.requests) < 64 {
			pending.requests = append(pending.requests, request)
			m.pendingMu.Unlock()
			<-pending.done
			return
		}
		if m.pendingHealth == nil {
			m.pendingHealth = make(map[string]*observationBatch)
		}
		batch = &observationBatch{requests: []requestObservation{request}, done: make(chan struct{})}
		m.pendingHealth[modelKey] = batch
		m.pendingMu.Unlock()
		defer close(batch.done)
	}
	end, err := m.beginObservation(attempts)
	if batch != nil {
		m.pendingMu.Lock()
		if m.pendingHealth[modelKey] == batch {
			delete(m.pendingHealth, modelKey)
		}
		m.pendingMu.Unlock()
	}
	if err != nil {
		common.SysError("line manager shared health unavailable: " + err.Error())
		return
	}
	defer end()
	requests := []requestObservation{request}
	if batch != nil {
		requests = batch.requests
	}
	samples := make(map[string][]healthkit.Sample)
	m.mu.RLock()
	for _, observation := range requests {
		outcomes := observationOutcomes(observation.attempts, observation.epochs, observation.config)
		for key, item := range outcomes {
			if !item.matches(m.snapshot.Config, observation.config.Policies.Enabled) {
				continue
			}
			if epoch, ready := m.currentHealthEpochLocked(item.entity); !ready || epoch != item.epoch {
				continue
			}
			samples[key] = append(samples[key], healthkit.Sample{RequestID: observation.requestID, Epoch: item.epoch, At: time.Now(), Outcome: item.outcome})
		}
	}
	m.mu.RUnlock()
	if len(samples) == 0 {
		return
	}
	keys := make([]string, 0, len(samples))
	for key := range samples {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	staged, publish := m.engine.Stage(keys)
	states := make([]healthkit.State, 0, len(keys))
	events := []healthkit.Event{}
	sources := map[string]string{}
	for _, key := range keys {
		var latest healthkit.State
		for _, sample := range samples[key] {
			state, event, err := staged.Observe(key, sample)
			if err != nil && !errors.Is(err, healthkit.ErrStaleEpoch) {
				common.SysError("line manager observe: " + err.Error())
				continue
			}
			latest = state
			if event != nil {
				events = append(events, *event)
				sources[key] = sample.RequestID
			}
		}
		if latest.Key != "" {
			states = append(states, latest)
		}
	}
	if err := m.persistStagedHealth(states, events, sources, publish); err != nil {
		m.mu.Lock()
		for _, key := range keys {
			m.engine.SetComplete(key, false)
		}
		m.mu.Unlock()
		common.SysError("line manager health persistence: " + err.Error())
		return
	}
	for _, state := range states {
		m.syncNativeHealth(state, false)
	}
}

// Native manual disables and unrelated automatic disables retain ownership.
// Restore uses the native compare-and-swap other_info helper, so a concurrent
// manual operation replacing its reason cannot be overwritten by recovery.
func (m *Manager) syncNativeHealth(state healthkit.State, allowManualEnable bool) {
	if m.clustered() {
		if err := m.syncClusterNativeHealth(state, allowManualEnable); err != nil {
			common.SysError("line manager shared native status: " + err.Error())
		}
		return
	}
	id, name, err := parseHealthKey(state.Key)
	if err != nil || name != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if state.Phase == healthkit.Deprioritized {
		return
	}
	// Match the native status API's per-channel lock through DB, abilities and
	// cache updates, so a concurrent native manual operation cannot be reordered.
	pollingLock := model.GetChannelPollingLock(id)
	if err := model.LockChannelMutexContext(ctx, pollingLock); err != nil {
		common.SysError("line manager native status lock: " + err.Error())
		return
	}
	defer pollingLock.Unlock()
	// Keep the epoch stable through CAS. All SQL and both native locks share
	// the same deadline, so a stalled native database cannot pin this lock forever.
	m.mu.RLock()
	defer m.mu.RUnlock()
	current, ok := m.states[state.Key]
	if !ok || current.Epoch != state.Epoch || current.Status != string(state.Phase) {
		return
	}
	desired := common.ChannelStatusEnabled
	if state.Phase == healthkit.Disabled {
		desired = common.ChannelStatusAutoDisabled
		if state.Manual {
			desired = common.ChannelStatusManuallyDisabled
		}
	}
	alreadyOwned := false
	written, err := model.UpdateChannelOtherInfoContext(ctx, id, func(channel *model.Channel) (map[string]any, error) {
		info := channel.GetOtherInfo()
		reason, _ := info["status_reason"].(string)
		owned := strings.HasPrefix(reason, nativeHealthOwner+state.Key+":")
		// A native operator can change only status, leaving our previous owner
		// marker intact. Ownership never overrides a newer manual stop.
		if channel.Status == common.ChannelStatusManuallyDisabled && !state.Manual && !allowManualEnable {
			return nil, nil
		}
		if desired == common.ChannelStatusEnabled {
			if !owned {
				return nil, nil
			}
			if channel.Key == "" {
				return nil, nil
			}
			if channel.ChannelInfo.IsMultiKey {
				usable := false
				for index := range channel.GetKeys() {
					status, exists := channel.ChannelInfo.MultiKeyStatusList[index]
					if !exists || status == common.ChannelStatusEnabled {
						usable = true
						break
					}
				}
				if !usable {
					return nil, nil
				}
			}
			if channel.Status == common.ChannelStatusEnabled {
				alreadyOwned = true
				return nil, nil
			}
			if channel.Status == common.ChannelStatusManuallyDisabled && !allowManualEnable {
				return nil, nil
			}
		} else {
			if channel.Status != common.ChannelStatusEnabled && !owned {
				return nil, nil
			}
			if channel.Status == desired && !(state.Manual && owned && reason != fmt.Sprintf("%s%s:%d", nativeHealthOwner, state.Key, state.Epoch)) {
				alreadyOwned = owned
				return nil, nil
			}
		}
		info["status_reason"] = fmt.Sprintf("%s%s:%d", nativeHealthOwner, state.Key, state.Epoch)
		info["status_time"] = time.Now().Unix()
		channel.SetOtherInfo(info)
		return map[string]any{"status": desired}, nil
	})
	if err != nil {
		common.SysError("line manager native status: " + err.Error())
		return
	}
	if written || alreadyOwned {
		if err := model.SyncChannelHealthContext(ctx, id, desired == common.ChannelStatusEnabled, written); err != nil {
			common.SysError("line manager native abilities: " + err.Error())
			return
		}
		if common.MemoryCacheEnabled {
			model.CacheUpdateChannelStatus(id, desired)
		}
	}
}
