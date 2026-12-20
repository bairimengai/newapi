package linemanager

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// Only deterministic evidence conflicts may be quarantined. A database outage
// is retryable and must never be confused with a damaged diagnostic record.
var ErrDiagnosticConflict = errors.New("diagnostic evidence conflicts with persisted identity")

type traceSpool struct {
	mu                                                                    sync.Mutex
	directory                                                             string
	maxFiles                                                              int
	maxBytes, maxRecordBytes                                              int64
	entries                                                               map[string]traceSpoolEntry
	quarantine                                                            map[string]SpoolQuarantineRecord
	reserved                                                              map[string]bool
	retrying                                                              map[string]bool
	bytes, writeFailures, replayFailures, lost, replayed, quarantineTotal int64
	lastError, counterError                                               string
	unavailable, replaying, stateCorrupt                                  bool
}
type traceSpoolEntry struct {
	Size, CreatedAt int64
	Generation      uint64
}

// Version 1 final trace files remain readable. Version 2 adds immutable events;
// no replay path invokes inference, settlement or health observation.
type traceSpoolEnvelope struct {
	RegisteredNS int64     `json:"registered_ns,omitempty"`
	ClosedNS     int64     `json:"closed_ns,omitempty"`
	Version      int       `json:"version"`
	CreatedAt    int64     `json:"created_at"`
	Trace        Trace     `json:"trace"`
	Kind         string    `json:"kind,omitempty"`
	EventID      string    `json:"event_id,omitempty"`
	Incident     *Incident `json:"incident,omitempty"`
	Recipients   string    `json:"recipients,omitempty"`
}
type SpoolQuarantineRecord struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	CreatedAt    int64  `json:"created_at"`
	Size         int64  `json:"size"`
	Reason       string `json:"reason"`
	Retries      int    `json:"retries"`
	LastActorID  int    `json:"last_actor_id"`
	LastNote     string `json:"last_note"`
	OriginalName string `json:"original_name"`
}
type spoolPersistentState struct {
	Version         int                              `json:"version"`
	WriteFailures   int64                            `json:"write_failures"`
	ReplayFailures  int64                            `json:"replay_failures"`
	Lost            int64                            `json:"lost"`
	Replayed        int64                            `json:"replayed"`
	QuarantineTotal int64                            `json:"quarantine_total"`
	Quarantine      map[string]SpoolQuarantineRecord `json:"quarantine"`
	LastError       string                           `json:"last_error"`
}
type TraceSpoolStatus struct {
	Enabled                 bool   `json:"enabled"`
	Ready                   bool   `json:"ready"`
	Pending                 int    `json:"pending"`
	Quarantined             int    `json:"quarantined"`
	QuarantinedBytes        int64  `json:"quarantined_bytes"`
	QuarantineTotal         int64  `json:"quarantine_total"`
	Bytes                   int64  `json:"bytes"`
	Reserved                int    `json:"reserved"`
	ReservedBytes           int64  `json:"reserved_bytes"`
	MaxFiles                int    `json:"max_files"`
	MaxBytes                int64  `json:"max_bytes"`
	MaxRecordBytes          int64  `json:"max_record_bytes"`
	OldestSeconds           int64  `json:"oldest_seconds"`
	WriteFailures           int64  `json:"write_failures"`
	ReplayFailures          int64  `json:"replay_failures"`
	Lost                    int64  `json:"lost"`
	Replayed                int64  `json:"replayed"`
	LastError               string `json:"last_error"`
	CounterPersistenceError string `json:"counter_persistence_error"`
	CounterScope            string `json:"counter_scope"`
	StorageScope            string `json:"storage_scope"`
	Node                    string `json:"node,omitempty"`
	SingleInstance          bool   `json:"single_instance"`
}

var traceSpools sync.Map

// Atomic replace reports whether the final pathname exists even when the
// directory sync failed. Such evidence stays tracked and never counts as lost.
func atomicSpoolWrite(directory, name string, data []byte) (bool, error) {
	prefix := ".spool-pending-"
	if name == ".spool-state.json" {
		prefix = ".spool-state-pending-"
	}
	f, err := os.CreateTemp(directory, prefix)
	if err != nil {
		return false, err
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return false, err
	}
	if err = os.Rename(temporary, filepath.Join(directory, name)); err != nil {
		return false, err
	}
	return true, syncSpoolDirectory(directory)
}
func syncSpoolDirectory(directory string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (s *traceSpool) saveStateLocked() error {
	if s.directory == "" {
		return nil
	}
	if s.stateCorrupt {
		return errors.New(s.counterError)
	}
	state := spoolPersistentState{Version: 1, WriteFailures: s.writeFailures, ReplayFailures: s.replayFailures, Lost: s.lost, Replayed: s.replayed, QuarantineTotal: s.quarantineTotal, Quarantine: s.quarantine, LastError: s.lastError}
	data, err := common.Marshal(state)
	if err == nil && len(data) > 16<<20 {
		err = errors.New("counter metadata exceeds 16 MiB")
	}
	if err == nil {
		_, err = atomicSpoolWrite(s.directory, ".spool-state.json", data)
	}
	if err != nil {
		s.counterError = "diagnostic counters could not be persisted; new enhanced requests are blocked"
		return errors.New(s.counterError)
	}
	s.counterError = ""
	return nil
}
func readSpoolFile(path string, maximum int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maximum {
		return nil, errors.New("invalid diagnostic record type or size")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maximum+1))
	if int64(len(data)) > maximum {
		return nil, errors.New("diagnostic record exceeds capacity")
	}
	return data, err
}
func spoolEnvelopeName(e traceSpoolEnvelope) (string, error) {
	if e.Version == 1 && e.Trace.ID != "" && e.Trace.Status != "" && e.Trace.Status != "running" {
		return notificationHash(e.Trace.ID) + ".json", nil
	}
	if e.Version == 2 && e.Kind == "incident" && validSpoolFilename(e.EventID+".json") && e.Incident != nil && e.Incident.RequestID != "" && slices.Contains(notificationEventKinds, e.Incident.Kind) {
		return notificationHash("incident:"+e.EventID) + ".json", nil
	}
	return "", errors.New("invalid diagnostic spool envelope")
}
func (m *Manager) InitTraceSpool() error {
	if _, exists := traceSpools.Load(m); exists {
		return nil
	}
	s := &traceSpool{directory: strings.TrimSpace(os.Getenv("LINE_DIAGNOSTIC_SPOOL_DIR")), maxFiles: 10000, maxBytes: 256 << 20, maxRecordBytes: 1 << 20, entries: map[string]traceSpoolEntry{}, quarantine: map[string]SpoolQuarantineRecord{}, reserved: map[string]bool{}, retrying: map[string]bool{}}
	if s.directory == "" {
		traceSpools.Store(m, s)
		return nil
	}
	if !filepath.IsAbs(s.directory) {
		return errors.New("diagnostic spool directory must be absolute")
	}
	for _, item := range []struct {
		name   string
		target *int64
	}{{"LINE_DIAGNOSTIC_SPOOL_MAX_BYTES", &s.maxBytes}, {"LINE_DIAGNOSTIC_SPOOL_MAX_RECORD_BYTES", &s.maxRecordBytes}} {
		if value := os.Getenv(item.name); value != "" {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 1024 {
				return errors.New("invalid diagnostic spool byte capacity")
			}
			*item.target = n
		}
	}
	if value := os.Getenv("LINE_DIAGNOSTIC_SPOOL_MAX_FILES"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 1000000 {
			return errors.New("invalid diagnostic spool file capacity")
		}
		s.maxFiles = n
	}
	if s.maxRecordBytes > s.maxBytes {
		return errors.New("diagnostic record capacity exceeds total spool capacity")
	}
	s.directory = filepath.Clean(s.directory)
	if cwd, err := os.Getwd(); err == nil {
		for current := cwd; current != filepath.Dir(current); current = filepath.Dir(current) {
			if _, err = os.Stat(filepath.Join(current, ".git")); err == nil {
				rel, relErr := filepath.Rel(current, s.directory)
				if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
					return errors.New("diagnostic spool must be outside the source checkout")
				}
				break
			}
		}
	}
	if err := os.MkdirAll(filepath.Join(s.directory, "quarantine"), 0700); err != nil {
		return errors.New("cannot create diagnostic spool directory")
	}
	// Refuse a symlinked quarantine directory, including on startup after repair.
	if info, err := os.Lstat(filepath.Join(s.directory, "quarantine")); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid diagnostic quarantine directory")
	}
	if data, err := readSpoolFile(filepath.Join(s.directory, ".spool-state.json"), 16<<20); err == nil {
		var state spoolPersistentState
		if common.Unmarshal(data, &state) != nil || state.Version != 1 {
			s.stateCorrupt = true
			s.counterError = "persistent diagnostic counter state is corrupt; restore the state file from backup and restart"
		} else {
			s.writeFailures, s.replayFailures, s.lost, s.replayed, s.quarantineTotal = state.WriteFailures, state.ReplayFailures, state.Lost, state.Replayed, state.QuarantineTotal
			s.lastError = state.LastError
			if state.Quarantine != nil {
				s.quarantine = state.Quarantine
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		s.stateCorrupt = true
		s.counterError = "persistent diagnostic counter state is unreadable; restore the state file from backup and restart"
	}
	entries, err := os.ReadDir(s.directory)
	if err != nil {
		return errors.New("cannot read diagnostic spool directory")
	}
	for _, entry := range entries {
		pending := strings.HasPrefix(entry.Name(), ".spool-pending-")
		if !validSpoolFilename(entry.Name()) && !pending {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("invalid diagnostic spool record type")
		}
		name := entry.Name()
		if pending {
			var envelope traceSpoolEnvelope
			data, readErr := readSpoolFile(filepath.Join(s.directory, name), s.maxRecordBytes)
			if readErr == nil && common.Unmarshal(data, &envelope) == nil {
				if target, validErr := spoolEnvelopeName(envelope); validErr == nil {
					if _, statErr := os.Stat(filepath.Join(s.directory, target)); errors.Is(statErr, os.ErrNotExist) {
						if os.Rename(filepath.Join(s.directory, name), filepath.Join(s.directory, target)) == nil {
							name = target
						}
					}
				}
			}
		}
		s.entries[name] = traceSpoolEntry{Size: info.Size(), CreatedAt: info.ModTime().Unix()}
		s.bytes += info.Size()
	}
	quarantined, err := os.ReadDir(filepath.Join(s.directory, "quarantine"))
	if err != nil {
		return errors.New("cannot read diagnostic quarantine directory")
	}
	seen := map[string]bool{}
	for _, entry := range quarantined {
		if !validSpoolFilename(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("invalid diagnostic quarantine record type")
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		seen[id] = true
		record, exists := s.quarantine[id]
		if !exists {
			record = SpoolQuarantineRecord{ID: id, Kind: "unknown", CreatedAt: info.ModTime().Unix(), Reason: "quarantined evidence recovered after interrupted metadata write"}
			s.quarantineTotal++
		}
		record.Size = info.Size()
		s.quarantine[id] = record
		s.bytes += info.Size()
	}
	for id := range s.quarantine {
		if !seen[id] {
			delete(s.quarantine, id)
			s.lost++
			s.lastError = "quarantined diagnostic evidence is missing from disk"
		}
	}
	if err := s.saveStateLocked(); err != nil && !s.stateCorrupt {
		return err
	}
	traceSpools.Store(m, s)
	return nil
}
func validSpoolFilename(name string) bool {
	if len(name) != 69 || !strings.HasSuffix(name, ".json") {
		return false
	}
	for _, r := range name[:64] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func (m *Manager) traceSpool() (*traceSpool, error) {
	if err := m.InitTraceSpool(); err != nil {
		return nil, err
	}
	value, _ := traceSpools.Load(m)
	return value.(*traceSpool), nil
}
func (m *Manager) SpoolStatus() TraceSpoolStatus {
	node := ""
	if m.clustered() {
		node = m.cluster.node
	}
	s, err := m.traceSpool()
	if err != nil {
		return TraceSpoolStatus{Enabled: true, LastError: err.Error(), CounterScope: "unavailable", StorageScope: "node", Node: node, SingleInstance: !m.clustered()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := "persistent_since_spool_creation"
	if s.directory == "" {
		scope = "since_process_start_spool_disabled"
	}
	if m.clustered() {
		scope = "node_" + scope
	}
	result := TraceSpoolStatus{Enabled: s.directory != "", Ready: s.directory != "" && !s.unavailable && s.counterError == "", Pending: len(s.entries), Quarantined: len(s.quarantine), QuarantineTotal: s.quarantineTotal, Bytes: s.bytes, Reserved: len(s.reserved), ReservedBytes: int64(len(s.reserved)) * s.maxRecordBytes, MaxFiles: s.maxFiles, MaxBytes: s.maxBytes, MaxRecordBytes: s.maxRecordBytes, WriteFailures: s.writeFailures, ReplayFailures: s.replayFailures, Lost: s.lost, Replayed: s.replayed, LastError: s.lastError, CounterPersistenceError: s.counterError, CounterScope: scope, StorageScope: "node", Node: node, SingleInstance: !m.clustered()}
	for _, entry := range s.entries {
		result.OldestSeconds = max(result.OldestSeconds, time.Now().Unix()-entry.CreatedAt)
	}
	for _, entry := range s.quarantine {
		result.QuarantinedBytes += entry.Size
	}
	return result
}
func (m *Manager) ReserveTraceSpool(requestID string) error {
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == "" {
		return nil
	}
	if requestID == "" {
		return errors.New("diagnostic request ID is required")
	}
	if s.reserved[requestID] {
		return nil
	}
	if s.unavailable || s.counterError != "" {
		return errors.New("diagnostic spool is unavailable")
	}
	if len(s.entries)+len(s.quarantine)+len(s.reserved) >= s.maxFiles || s.bytes+int64(len(s.reserved)+1)*s.maxRecordBytes > s.maxBytes {
		return errors.New("diagnostic spool capacity is reserved or full")
	}
	s.reserved[requestID] = true
	return nil
}
func (m *Manager) ReleaseTraceSpool(requestID string) {
	if value, ok := traceSpools.Load(m); ok {
		s := value.(*traceSpool)
		s.mu.Lock()
		delete(s.reserved, requestID)
		s.mu.Unlock()
	}
}
func (m *Manager) AdmitDiagnostics() error {
	status := m.SpoolStatus()
	if !status.Enabled {
		return nil
	}
	if !status.Ready || status.Pending+status.Quarantined+status.Reserved >= status.MaxFiles || status.Bytes+status.ReservedBytes+status.MaxRecordBytes > status.MaxBytes {
		return errors.New("diagnostic spool cannot admit another request")
	}
	return nil
}
func sanitizeSpoolTrace(trace Trace) Trace {
	trace.Error = safeIncidentText(trace.Error)
	trace.Payload = ""
	trace.Attempts = slices.Clone(trace.Attempts)
	for i := range trace.Attempts {
		trace.Attempts[i].Error = safeIncidentText(trace.Attempts[i].Error)
		trace.Attempts[i].QualityReason = safeIncidentText(trace.Attempts[i].QualityReason)
	}
	return trace
}
func (m *Manager) PersistFinalTrace(trace Trace) error {
	trace = sanitizeSpoolTrace(trace)
	defer m.ReleaseTraceSpool(trace.ID)
	if err := m.SaveTrace(trace); err == nil {
		return nil
	}
	return m.enqueueSpool(traceSpoolEnvelope{Version: 1, CreatedAt: time.Now().Unix(), Trace: trace, RegisteredNS: trace.RegisteredNS, ClosedNS: trace.ClosedNS}, trace.ID)
}
func (m *Manager) enqueueSpool(envelope traceSpoolEnvelope, reservation string) error {
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeFailures++
	defer func() { _ = s.saveStateLocked() }()
	if s.directory == "" {
		s.lost++
		s.lastError = "database write failed and persistent diagnostic spool is disabled"
		return errors.New(s.lastError)
	}
	name, err := spoolEnvelopeName(envelope)
	if err != nil {
		s.lost++
		s.lastError = err.Error()
		return err
	}
	data, err := common.Marshal(envelope)
	if err != nil {
		s.lost++
		s.lastError = "cannot encode diagnostic evidence"
		return errors.New(s.lastError)
	}
	old, exists := s.entries[name]
	if exists {
		previous, readErr := s.readEnvelopeLocked(name, filepath.Join(s.directory, name))
		if readErr == nil {
			// Envelope timestamps may differ on a repeated callback, but evidence
			// may never be silently replaced by a different final result.
			previous.CreatedAt = envelope.CreatedAt
			previousData, encodeErr := common.Marshal(previous)
			if encodeErr == nil && string(previousData) == string(data) {
				return nil
			}
		}
		s.lost++
		s.lastError = "conflicting queued diagnostic was rejected; original evidence remains preserved"
		return errors.New(s.lastError)
	}
	others := len(s.reserved)
	if s.reserved[reservation] {
		others--
	}
	files := len(s.entries) + len(s.quarantine) + others
	if !exists {
		files++
	}
	if int64(len(data)) > s.maxRecordBytes || files > s.maxFiles || s.bytes-old.Size+int64(len(data))+int64(others)*s.maxRecordBytes > s.maxBytes {
		s.lost++
		s.lastError = "diagnostic evidence exceeded bounded spool capacity"
		return errors.New(s.lastError)
	}
	committed, writeErr := atomicSpoolWrite(s.directory, name, data)
	if committed {
		s.entries[name] = traceSpoolEntry{Size: int64(len(data)), CreatedAt: envelope.CreatedAt, Generation: old.Generation + 1}
		s.bytes = s.bytes - old.Size + int64(len(data))
	}
	if writeErr != nil {
		s.unavailable = true
		if !committed {
			s.lost++
		}
		s.lastError = "persistent diagnostic write failed"
		return errors.New(s.lastError)
	}
	s.lastError = "database write failed; diagnostic evidence durably queued"
	return nil
}
func (s *traceSpool) readEnvelopeLocked(name, path string) (traceSpoolEnvelope, error) {
	var envelope traceSpoolEnvelope
	data, err := readSpoolFile(path, s.maxRecordBytes)
	if err != nil {
		return envelope, err
	}
	if err = common.Unmarshal(data, &envelope); err != nil {
		return envelope, errors.New("invalid diagnostic JSON; restore original evidence from backup before retry")
	}
	target, err := spoolEnvelopeName(envelope)
	if err != nil || target != name {
		return envelope, errors.New("invalid diagnostic envelope identity; original evidence must be restored")
	}
	return envelope, nil
}
func (m *Manager) restoreSpoolEnvelope(envelope traceSpoolEnvelope) error {
	if envelope.Version == 1 {
		envelope.Trace.RegisteredNS = envelope.RegisteredNS
		envelope.Trace.ClosedNS = envelope.ClosedNS
		return m.RestoreFinalTrace(sanitizeSpoolTrace(envelope.Trace))
	}
	incident := *envelope.Incident
	incident.Recipients = envelope.Recipients
	return m.restoreIncident(envelope.EventID, incident)
}
func (s *traceSpool) quarantineLocked(name, reason, kind string) error {
	entry := s.entries[name]
	id := strings.TrimSuffix(name, ".json")
	if !validSpoolFilename(name) {
		id = notificationHash(name)
	}
	// Never overwrite older quarantined evidence with a second conflict.
	if _, exists := s.quarantine[id]; exists {
		id = notificationHash(fmt.Sprintf("%s:%d:%d", name, time.Now().UnixNano(), entry.Generation))
	}
	if err := os.Rename(filepath.Join(s.directory, name), filepath.Join(s.directory, "quarantine", id+".json")); err != nil {
		return errors.New("cannot isolate invalid diagnostic evidence")
	}
	s.quarantine[id] = SpoolQuarantineRecord{ID: id, Kind: kind, CreatedAt: entry.CreatedAt, Size: entry.Size, Reason: safeIncidentText(reason), OriginalName: name}
	delete(s.entries, name)
	s.quarantineTotal++
	if err := syncSpoolDirectory(filepath.Join(s.directory, "quarantine")); err != nil {
		return err
	}
	return syncSpoolDirectory(s.directory)
}
func (m *Manager) ReplayTraceSpool(limit int) error {
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directory == "" || s.replaying {
		return nil
	}
	s.replaying = true
	defer func() { s.replaying = false; _ = s.saveStateLocked() }()
	names := make([]string, 0, len(s.entries))
	for name := range s.entries {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if s.entries[a].CreatedAt < s.entries[b].CreatedAt {
			return -1
		}
		if s.entries[a].CreatedAt > s.entries[b].CreatedAt {
			return 1
		}
		return strings.Compare(a, b)
	})
	var failures []error
	for _, name := range names[:min(len(names), max(1, min(limit, 100)))] {
		generation := s.entries[name].Generation
		path := filepath.Join(s.directory, name)
		envelope, readErr := s.readEnvelopeLocked(name, path)
		invalid := readErr != nil
		if errors.Is(readErr, os.ErrNotExist) {
			s.lost++
			s.replayFailures++
			s.bytes -= s.entries[name].Size
			delete(s.entries, name)
			s.lastError = "pending diagnostic evidence is missing from disk; gap counter preserved"
			failures = append(failures, errors.New(s.lastError))
			continue
		}
		if readErr == nil {
			s.mu.Unlock()
			readErr = m.restoreSpoolEnvelope(envelope)
			s.mu.Lock()
			invalid = errors.Is(readErr, ErrDiagnosticConflict)
		}
		if current, exists := s.entries[name]; !exists || current.Generation != generation {
			continue
		}
		if readErr != nil {
			s.replayFailures++
			s.lastError = "diagnostic replay failed; evidence preserved"
			if invalid {
				kind := envelope.Kind
				if kind == "" {
					kind = "trace"
				}
				if isolateErr := s.quarantineLocked(name, readErr.Error(), kind); isolateErr != nil {
					failures = append(failures, isolateErr)
				}
			}
			failures = append(failures, fmt.Errorf("%s: %s", s.lastError, safeIncidentText(readErr.Error())))
			continue
		}
		if removeErr := os.Remove(path); removeErr != nil {
			s.replayFailures++
			failures = append(failures, errors.New("replayed diagnostic could not be removed; repeat is idempotent"))
			continue
		}
		s.bytes -= s.entries[name].Size
		delete(s.entries, name)
		s.replayed++
	}
	if len(failures) == 0 && len(s.entries) == 0 && len(s.quarantine) == 0 {
		s.lastError = ""
	}
	if s.unavailable {
		probe, probeErr := os.CreateTemp(s.directory, ".spool-probe-")
		if probeErr == nil {
			name := probe.Name()
			probeErr = probe.Sync()
			_ = probe.Close()
			_ = os.Remove(name)
		}
		if probeErr == nil {
			s.unavailable = false
		} else {
			failures = append(failures, errors.New("diagnostic spool remains unwritable"))
		}
	}
	return errors.Join(failures...)
}
func (m *Manager) SpoolQuarantine(page, size int) ([]SpoolQuarantineRecord, int, error) {
	s, err := m.traceSpool()
	if err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]SpoolQuarantineRecord, 0, len(s.quarantine))
	for _, item := range s.quarantine {
		item.OriginalName = ""
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b SpoolQuarantineRecord) int {
		if a.CreatedAt < b.CreatedAt {
			return -1
		}
		if a.CreatedAt > b.CreatedAt {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	total := len(items)
	size = max(1, min(size, 100))
	start := min(total, (max(page, 1)-1)*size)
	return items[start:min(total, start+size)], total, nil
}

// Retry accepts no replacement payload. An administrator may restore the exact
// file from a trusted backup; malformed JSON and identity conflicts stay kept.
func (m *Manager) RetrySpoolQuarantine(id string, actorID int, note string) error {
	if !validSpoolFilename(id+".json") || actorID < 1 || len(note) > 500 {
		return errors.New("invalid diagnostic retry request")
	}
	s, err := m.traceSpool()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.quarantine[id]
	if !exists {
		return errors.New("quarantined diagnostic not found")
	}
	if s.retrying[id] {
		return errors.New("diagnostic retry is already running")
	}
	record.Retries++
	record.LastActorID = actorID
	record.LastNote = safeIncidentText(note)
	s.quarantine[id] = record
	if err = s.saveStateLocked(); err != nil {
		return err
	}
	name := record.OriginalName
	if !validSpoolFilename(name) {
		name = id + ".json"
	}
	path := filepath.Join(s.directory, "quarantine", id+".json")
	if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
		s.bytes += info.Size() - record.Size
		record.Size = info.Size()
		s.quarantine[id] = record
	}
	envelope, err := s.readEnvelopeLocked(name, path)
	if err != nil {
		return err
	}
	s.retrying[id] = true
	s.mu.Unlock()
	err = m.restoreSpoolEnvelope(envelope)
	s.mu.Lock()
	delete(s.retrying, id)
	if err != nil {
		s.replayFailures++
		record.Reason = safeIncidentText(err.Error())
		s.quarantine[id] = record
		_ = s.saveStateLocked()
		return err
	}
	if err = os.Remove(path); err != nil {
		return errors.New("restored evidence could not be removed; another retry is idempotent")
	}
	s.bytes -= record.Size
	delete(s.quarantine, id)
	s.replayed++
	return s.saveStateLocked()
}
func RegisterSpoolManagement(group *gin.RouterGroup) {
	group.GET("/diagnostics/spool/quarantine", func(c *gin.Context) {
		page, size := pagination(c)
		items, total, err := Default.SpoolQuarantine(page, size)
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total, "repair_policy": "restore exact evidence from backup; retry never runs inference, health sampling or billing"})
	})
	group.POST("/diagnostics/spool/quarantine/:id/retry", func(c *gin.Context) {
		var input struct {
			Note string `json:"note"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if err := Default.RetrySpoolQuarantine(c.Param("id"), c.GetInt("id"), input.Note); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"restored": true})
	})
}
