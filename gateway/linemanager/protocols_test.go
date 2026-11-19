package linemanager

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func TestMediaObservationUsesPayloadAndDoesNotInventTokens(t *testing.T) {
	for _, tc := range []struct {
		name, path, contentType, body string
		outcome                       healthkit.Outcome
	}{
		{"image", "/v1/images/generations", "application/json", `{"data":[{"url":"https://example.invalid/a.png"}]}`, healthkit.Success},
		{"image-empty", "/v1/images/generations", "application/json", `{"data":[{"revised_prompt":"not an image"}]}`, healthkit.Failure},
		{"image-object", "/v1/images/generations", "application/json", `{"data":{"b64_json":"aW1hZ2U="}}`, healthkit.Success},
		{"audio", "/v1/audio/speech", "audio/mpeg", "binary-audio", healthkit.Success},
		{"audio-empty", "/v1/audio/speech", "audio/mpeg", "", healthkit.Failure},
		{"transcript", "/v1/audio/transcriptions", "application/json", `{"text":"hello"}`, healthkit.Success},
		{"transcript-text", "/v1/audio/transcriptions", "text/plain", "hello", healthkit.Success},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			r := &Request{Config: DefaultConfig()}
			// These text rules must not silently treat audio/images as empty text.
			r.Config.Quality.RequireText = true
			r.Config.Quality.MinOutputTokens = 100
			c.Set(requestKey, r)
			o := StartObservation(c, false)
			response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{tc.contentType}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			ObserveUpstream(c, response)
			_, err := io.Copy(c.Writer, response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			evidence := r.ProtocolEvidence(c, o, o.Evidence(true), nil)
			assessment := healthkit.Assess(ProtocolQualityForKind(o.protocol.kind, qualityRule(r.Config.Quality)), evidence)
			assert.Equal(t, tc.outcome, assessment.Outcome)
			assert.Nil(t, evidence.OutputTokens)
			assert.Equal(t, "unknown", evidence.UsageSource)
			assert.Nil(t, o.firstText)
		})
	}
}

func TestNonTextRetryRequiresRejectionAndStopsAtAcceptance(t *testing.T) {
	for _, kind := range []string{"image", "audio", "task", "realtime"} {
		t.Run(kind, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			r := &Request{Config: DefaultConfig()}
			o := StartObservation(c, false)
			o.protocol.kind = kind
			err := types.NewErrorWithStatusCode(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, 503)
			for _, status := range []int{0, 200, 202, 500, 502, 503, 504} {
				o.upstreamStatus = status
				assert.False(t, r.ProtocolRetryAllowed(c, o, err), "status %d cannot prove no work was accepted", status)
			}
			o.upstreamStatus = 429
			assert.True(t, r.ProtocolRetryAllowed(c, o, err))
			ObserveTaskAcceptance(c, "task-1", "upstream-1")
			assert.False(t, r.ProtocolRetryAllowed(c, o, err), "accepted work must never be replayed")
			o.protocol.accepted = false
			o.protocol.sessionEstablished = true
			assert.False(t, r.ProtocolRetryAllowed(c, o, err), "connected sessions must never reconnect on another channel")
		})
	}
}

func TestTaskAndRealtimeEvidencePreservesLifecycleBoundaries(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/tasks/provider", nil)
	MarkTaskProtocol(c)
	r := &Request{Config: DefaultConfig()}
	o := StartObservation(c, false)
	ObserveTaskAcceptance(c, "native-task", "upstream-task")
	e := r.ProtocolEvidence(c, o, o.Evidence(true), nil)
	assert.True(t, e.Completed)
	assert.True(t, e.ProtocolValid)
	entry := Attempt{Success: true}
	ApplyProtocolAttempt(c, o, &entry)
	assert.Equal(t, "accepted", entry.ResultState, "submission acceptance is not final task completion")
	assert.Equal(t, "native-task", entry.TaskID)
	assert.Equal(t, "upstream-task", entry.UpstreamTaskID)
	o.Restore(c)
	c.Set(taskProtocolKey, false)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime?model=voice", nil)
	o = StartObservation(c, false)
	ObserveProtocolHandshake(c, 429, false)
	entry = Attempt{ResponseWritten: true}
	ApplyProtocolAttempt(c, o, &entry)
	assert.False(t, entry.ResponseWritten, "a local websocket upgrade has not delivered upstream session events")
	ObserveProtocolHandshake(c, 101, true)
	ObserveRealtimeUsage(c, &dto.RealtimeUsage{TotalTokens: 7, InputTokens: 3, OutputTokens: 4})
	e = r.ProtocolEvidence(c, o, o.Evidence(true), nil)
	assert.True(t, e.Completed)
	require.NotNil(t, e.OutputTokens)
	assert.Equal(t, int64(4), *e.OutputTokens)
	assert.Equal(t, "estimated", e.UsageSource, "native session totals may include locally counted turns")
	ApplyProtocolAttempt(c, o, &entry)
	assert.True(t, entry.ResponseWritten)
	assert.Equal(t, "session_closed", entry.ResultState)
	assert.Nil(t, o.firstText)
}

func TestProtocolScopeExcludesTaskReadsAndContinuations(t *testing.T) {
	for _, path := range []string{"/v1/tasks/task-1", "/v1/videos/video-1", "/v1/videos/video-1/remix"} {
		assert.Empty(t, ProtocolForPath(path).Kind)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos", nil)
	assert.Empty(t, ProtocolForRequest(c).Kind)
	c.Request = httptest.NewRequest(http.MethodPost, "/provider/custom-submit", nil)
	assert.Empty(t, ProtocolForRequest(c).Kind)
	MarkTaskProtocol(c)
	assert.Equal(t, "task", ProtocolForRequest(c).Kind)
}

func TestRealtimeFailureAttributionAndCleanupDoNotInventSuccess(t *testing.T) {
	for _, tc := range []struct {
		source  string
		outcome healthkit.Outcome
	}{
		{"upstream", healthkit.Failure}, {"caller", healthkit.Cancelled}, {"unknown", healthkit.Unknown},
	} {
		t.Run(tc.source, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			r := &Request{Config: DefaultConfig()}
			o := StartObservation(c, false)
			ObserveProtocolHandshake(c, 101, true)
			ObserveRealtimeFailure(c, tc.source)
			EndRealtimeObservation(c)
			ObserveRealtimeFailure(c, "upstream")
			ObserveRealtimeUsage(c, &dto.RealtimeUsage{TotalTokens: 5, InputTokens: 3, OutputTokens: 2})
			evidence := r.ProtocolEvidence(c, o, o.Evidence(true), nil)
			assert.Equal(t, tc.outcome, healthkit.Assess(ProtocolQualityRule(o, qualityRule(r.Config.Quality)), evidence).Outcome)
			assert.False(t, r.ProtocolRetryAllowed(c, o, types.NewError(errors.New("closed"), types.ErrorCodeBadResponse)))
		})
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	r := &Request{Config: DefaultConfig()}
	o := StartObservation(c, false)
	ObserveProtocolHandshake(c, 101, true)
	EndRealtimeObservation(c)
	ObserveRealtimeFailure(c, "upstream")
	ObserveRealtimeUsage(c, &dto.RealtimeUsage{})
	evidence := r.ProtocolEvidence(c, o, o.Evidence(true), nil)
	assert.Equal(t, healthkit.Success, healthkit.Assess(ProtocolQualityRule(o, qualityRule(r.Config.Quality)), evidence).Outcome, "cleanup after a graceful close is not an upstream failure")
}

func TestMultipartLineMappingPreservesFilesAndNativeBillingFields(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("model", "alias"))
	require.NoError(t, form.WriteField("n", "2"))
	file, err := form.CreateFormFile("image", "image.png")
	require.NoError(t, err)
	_, err = file.Write([]byte{0, 1, 2, 255})
	require.NoError(t, err)
	require.NoError(t, form.Close())
	storage, err := common.CreateBodyStorage(body.Bytes())
	require.NoError(t, err)
	defer storage.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	c.Request.Header.Set("Content-Type", form.FormDataContentType())
	c.Set(TargetModelKey, "image-target")
	mapped, err := MapMediaPassthrough(c, storage)
	require.NoError(t, err)
	defer mapped.Close()
	reader, err := mapped.NewReader()
	require.NoError(t, err)
	defer reader.Close()
	parsed, err := multipart.NewReader(reader, form.Boundary()).ReadForm(1 << 20)
	require.NoError(t, err)
	defer parsed.RemoveAll()
	assert.Equal(t, []string{"image-target"}, parsed.Value["model"])
	assert.Equal(t, []string{"2"}, parsed.Value["n"])
	require.Len(t, parsed.File["image"], 1)
	assert.Equal(t, "image.png", parsed.File["image"][0].Filename)
	image, err := parsed.File["image"][0].Open()
	require.NoError(t, err)
	defer image.Close()
	actual, err := io.ReadAll(image)
	require.NoError(t, err)
	assert.Equal(t, []byte{0, 1, 2, 255}, actual)
	original, err := storage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, body.Bytes(), original, "native ingress and retry storage must remain unchanged")
}

func TestProtocolTaskQueryUsesNativeOwnerAndDoesNotLeakPayload(t *testing.T) {
	m := testHealthManager(t)
	previous := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, m.db.AutoMigrate(&model.Task{}))
	require.NoError(t, m.SaveTrace(Trace{ID: "managed-task", UserID: 71, Status: "success", Attempts: []Attempt{{Protocol: "task", TaskID: "native-task", ChannelID: 12, ResultState: "accepted"}}}))
	require.NoError(t, m.db.Create(&model.Task{TaskID: "native-task", UserId: 71, ChannelId: 12, Status: model.TaskStatusFailure, FailReason: "secret-provider-key", Data: []byte(`{"payload":"private-answer"}`)}).Error)
	engine := gin.New()
	engine.GET("/logs/:id/tasks", m.ProtocolTaskStatusHTTP)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/logs/managed-task/tasks", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"FAILURE"`)
	assert.Contains(t, w.Body.String(), `"submission_state":"accepted"`)
	assert.NotContains(t, w.Body.String(), "secret-provider-key")
	assert.NotContains(t, w.Body.String(), "private-answer")
	require.NoError(t, m.db.Model(&model.Task{}).Where("task_id = ?", "native-task").Update("user_id", 72).Error)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/logs/managed-task/tasks", nil))
	assert.Contains(t, w.Body.String(), `"available":false`)
	assert.NotContains(t, w.Body.String(), `"status":"FAILURE"`)
}
