package desktop

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
)

func modelCatalog(ids ...string) []connect.Model {
	models := make([]connect.Model, 0, len(ids))
	for _, id := range ids {
		models = append(models, connect.Model{ID: id})
	}
	return models
}

func modelOptionIDs(options []ModelOption) []string {
	ids := make([]string, 0, len(options))
	for _, option := range options {
		ids = append(ids, option.ID)
	}
	return ids
}

func TestExplicitlyIncompatibleModelsAreSkippedAndCannotBeSaved(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		return []connect.Model{
			{ID: "non-text", Text: connect.TextUnsupported},
			{ID: "hidden", CodexHidden: true},
			{ID: "legacy-id-only"},
			{ID: "responses-text", Text: connect.TextSupported},
		}, nil
	}
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := c.State()
	if !slices.Equal(modelOptionIDs(before.ModelOptions), []string{assigned.Model, "legacy-id-only", "responses-text"}) ||
		!strings.Contains(before.ModelOptions[1].Label, "文本能力待验证") ||
		before.ModelChecks[0].Status != "unsupported" || before.ModelChecks[1].Status != "hidden" {
		t.Fatalf("unexpected options or model checks: %+v", before)
	}
	var calls []string
	c.ops.TestModel = func(_ context.Context, profile connect.Profile) error {
		calls = append(calls, profile.Model)
		if profile.Model == "legacy-id-only" {
			return modelCheckHTTPError(http.StatusNotFound)
		}
		return nil
	}
	if err := c.CheckModels(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	after := c.State()
	if !slices.Equal(calls, []string{"legacy-id-only", "responses-text"}) ||
		after.ModelChecks[0].Status != "unsupported" || after.ModelChecks[1].Status != "hidden" ||
		after.ModelChecks[2].Status != "undetermined" || after.ModelChecks[3].Status != "ok" {
		t.Fatalf("calls %v, checks %+v", calls, after.ModelChecks)
	}
	c.ops.SetModel = c.ops.Apply
	for _, id := range []string{"non-text", "hidden"} {
		if err := c.SelectModel(t.Context(), id); err == nil {
			t.Fatalf("saved excluded model %q", id)
		}
	}
	if err := c.SelectModel(t.Context(), "legacy-id-only"); err != nil || c.State().Model != "legacy-id-only" {
		t.Fatalf("ID-only model could not be saved: %v", err)
	}
}

func TestImageModelFallbackSkipsOnlyUnknownCapabilities(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	models := []connect.Model{
		{ID: "provider/GPT-IMAGE-2"},
		{ID: "chatgpt-image-latest"},
		{ID: "dall-e"},
		{ID: "gpt-image-text", Text: connect.TextSupported},
		{ID: "dall-e-unsupported", Text: connect.TextUnsupported},
		{ID: "chatgpt-image-hidden", CodexHidden: true},
		{ID: "gpt-vision-image-input"},
	}
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		return models, nil
	}
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := c.State()
	wantStatus := []string{"skipped", "skipped", "skipped", "pending", "unsupported", "hidden", "pending"}
	if !before.ModelChecksAvailable || len(before.ModelChecks) != len(wantStatus) {
		t.Fatalf("unexpected model availability or row count: %v, %d", before.ModelChecksAvailable, len(before.ModelChecks))
	}
	for i, check := range before.ModelChecks {
		if check.Model != models[i].ID || check.Status != wantStatus[i] || !check.CheckedAt.IsZero() {
			t.Fatalf("model %q: got %+v, want status %q", models[i].ID, check, wantStatus[i])
		}
	}
	wantChoices := []string{assigned.Model, "provider/GPT-IMAGE-2", "chatgpt-image-latest", "dall-e", "gpt-image-text", "gpt-vision-image-input"}
	if options := modelOptionIDs(before.ModelOptions); !slices.Equal(options, wantChoices) {
		t.Fatalf("model options %v, want %v", options, wantChoices)
	}

	var called []string
	c.ops.TestModel = func(_ context.Context, p connect.Profile) error {
		called = append(called, p.Model)
		return nil
	}
	if err := c.CheckModels(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	wantCalled := []string{"gpt-image-text", "gpt-vision-image-input"}
	if !slices.Equal(called, wantCalled) {
		t.Fatalf("tested %v, want %v", called, wantCalled)
	}
	c.ops.SetModel = c.ops.Apply
	if err := c.SelectModel(t.Context(), "provider/GPT-IMAGE-2"); err != nil || c.State().Model != "provider/GPT-IMAGE-2" {
		t.Fatalf("skipped model could not be saved: %v", err)
	}

	models = models[:3]
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c.State().ModelChecksAvailable {
		t.Fatal("an image-only catalog enabled text detection")
	}
	if err := c.CheckModels(t.Context(), nil); err == nil || !slices.Equal(called, wantCalled) {
		t.Fatalf("image-only check: called %v, error %v", called, err)
	}
}

func TestDefaultModelProvenanceSurvivesStorageAndLegacyRecords(t *testing.T) {
	for _, tc := range []struct {
		name, label string
		source      connect.ModelSource
	}{
		{name: "server", source: connect.ModelSourceServer, label: "管理员默认"},
		{name: "fallback", source: connect.ModelSourceFallback, label: "客户端兼容默认"},
		{name: "legacy", label: "默认来源未记录"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, proxy := deviceTest(t)
			profile := assigned
			profile.ModelSource = tc.source
			if err := c.saveEnrollment(enrollment{Profile: profile, ServerURL: address, DeviceKey: enrollmentKey}); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewController(c.home, c.stateDir, proxy, c.ops, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := reopened.State()
			if got.Model != assigned.Model || (got.AssignedModel != "") != (tc.source == connect.ModelSourceServer) ||
				len(got.ModelOptions) != 1 || !strings.Contains(got.ModelOptions[0].Label, tc.label) {
				t.Fatalf("unexpected model provenance: %+v", got)
			}
		})
	}
}

func TestModelSelectionSavesWithGatewayOffline(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	c.ops.ListModels = func(_ context.Context, p connect.Profile) ([]connect.Model, error) {
		if p != assigned {
			t.Fatal("model catalog was fetched for the wrong profile")
		}
		return modelCatalog("alternative", assigned.Model), nil
	}
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := c.State()
	if before.AssignedModel != assigned.Model || !slices.Equal(modelOptionIDs(before.ModelOptions), []string{assigned.Model, "alternative"}) {
		t.Fatal("unexpected model options or assigned default")
	}

	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		return nil, errors.New("gateway offline")
	}
	if err := c.RefreshModels(t.Context()); err == nil {
		t.Fatal("expected catalog refresh failure")
	}
	c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		t.Fatal("saving a local model fetched device authorization")
		return connect.DeviceConfig{}, nil
	}
	c.ops.TestModel = func(context.Context, connect.Profile) error {
		t.Fatal("saving a local model called the gateway")
		return nil
	}
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		t.Fatal("saving a local model refreshed the catalog")
		return nil, nil
	}
	c.ops.SetModel = c.ops.Apply
	if err := c.SelectModel(t.Context(), "alternative"); err != nil {
		t.Fatal(err)
	}
	after := c.State()
	if !after.Configured || after.Model != "alternative" || after.AssignedModel != assigned.Model || after.ModelOptionsError == "" ||
		!slices.Equal(modelOptionIDs(after.ModelOptions), []string{assigned.Model, "alternative"}) {
		t.Fatal("local selection or cached catalog was lost while offline")
	}
}

func TestCatalogRefreshDoesNotBlockLocalSave(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	loading, finish := make(chan struct{}), make(chan struct{})
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		close(loading)
		<-finish
		return modelCatalog("alternative"), nil
	}
	result := make(chan error, 1)
	go func() { result <- c.RefreshModels(t.Context()) }()
	<-loading
	c.ops.SetModel = c.ops.Apply
	err := c.SelectModel(t.Context(), assigned.Model)
	close(finish)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestCatalogRefreshDiscardsResultForReplacedEnrollment(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	before := c.State().ModelEnrollment
	loading, finish := make(chan struct{}), make(chan struct{})
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		close(loading)
		<-finish
		return modelCatalog("expired-catalog-option"), nil
	}
	result := make(chan error, 1)
	go func() { result <- c.RefreshModels(t.Context()) }()
	<-loading
	replacement := c.snapshot()
	replacement.DeviceKey += "-replacement"
	err := c.persist(replacement)
	close(finish)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	after := c.State()
	if after.ModelEnrollment == before || slices.Contains(modelOptionIDs(after.ModelOptions), "expired-catalog-option") {
		t.Fatal("a catalog request from the old enrollment changed the new options")
	}
}

type modelCheckHTTPError int

func (modelCheckHTTPError) Error() string     { return assigned.Key }
func (e modelCheckHTTPError) HTTPStatus() int { return int(e) }

func setTestCatalog(t *testing.T, c *Controller, models ...string) {
	t.Helper()
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) { return modelCatalog(models...), nil }
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func readModelTest[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for model check")
		var zero T
		return zero
	}
}

func TestCheckModelsUsesOnlyCurrentGatewayCatalog(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.CheckModels(t.Context(), nil); err == nil || len(c.State().ModelChecks) != 0 {
		t.Fatal("unpaired device could test models")
	}
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckModels(t.Context(), nil); err == nil {
		t.Fatal("started checks without loading the gateway catalog")
	}
	before, err := os.ReadFile(c.devicePath())
	if err != nil {
		t.Fatal(err)
	}
	catalog := []string{"z-success", "a-restricted", "b-timeout", "c-unsupported"}
	setTestCatalog(t, c, catalog...)
	for i, check := range c.State().ModelChecks {
		if check.Model != catalog[i] || check.Status != "pending" || !check.CheckedAt.IsZero() {
			t.Fatalf("unexpected pending row: %+v", check)
		}
	}
	var calls []string
	c.ops.TestModel = func(_ context.Context, p connect.Profile) error {
		if p.BaseURL != assigned.BaseURL || p.Key != assigned.Key {
			t.Fatal("model check used another gateway or credential")
		}
		calls = append(calls, p.Model)
		switch p.Model {
		case "a-restricted":
			return modelCheckHTTPError(http.StatusTooManyRequests)
		case "b-timeout":
			return context.DeadlineExceeded
		case "c-unsupported":
			return modelCheckHTTPError(http.StatusBadRequest)
		default:
			return nil
		}
	}
	var running []string
	notify := func() {
		for _, row := range c.State().ModelChecks {
			if row.Status == "running" {
				running = append(running, row.Model)
			}
		}
	}
	if err := c.CheckModels(t.Context(), notify); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, catalog) || !slices.Equal(running, catalog) {
		t.Fatalf("tested %v, reported %v; wanted %v", calls, running, catalog)
	}
	state := c.State()
	want := []string{"ok", "limited", "failed", "undetermined"}
	for i, check := range state.ModelChecks {
		if check.Status != want[i] || check.CheckedAt.IsZero() || check.Message == "" || strings.Contains(check.Message, assigned.Key) {
			t.Fatalf("unexpected model status: %+v", check)
		}
	}
	after, err := os.ReadFile(c.devicePath())
	if err != nil || !bytes.Equal(after, before) || state.ModelChecksRunning || state.Model != assigned.Model {
		t.Fatal("model checks changed saved credentials or the default model")
	}
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		return nil, errors.New("gateway offline")
	}
	if err := c.RefreshModels(t.Context()); err == nil || !slices.Equal(c.State().ModelChecks, state.ModelChecks) {
		t.Fatal("a failed refresh did not retain the saved results")
	}
	setTestCatalog(t, c, catalog[1])
	if kept := c.State().ModelChecks; !slices.Equal(kept, state.ModelChecks[1:2]) {
		t.Fatalf("refresh did not retain the continuing model's status: %+v", kept)
	}
	setTestCatalog(t, c, catalog[0], catalog[1])
	if first := c.State().ModelChecks[0]; first.Status != "pending" || !first.CheckedAt.IsZero() {
		t.Fatal("restoring a previously removed model reinstated its stale status")
	}
}

func TestCancelModelChecksPreservesLastCompletedResult(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	setTestCatalog(t, c, "one", "two")
	if err := c.CheckModels(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	last := c.State().ModelChecks[1]
	setTestCatalog(t, c, "one", "two", "three")
	started := make(chan string, 3)
	c.ops.TestModel = func(ctx context.Context, p connect.Profile) error {
		started <- p.Model
		if p.Model == "two" {
			<-ctx.Done()
		}
		return modelCheckHTTPError(http.StatusForbidden)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.CheckModels(ctx, nil) }()
	if one, two := readModelTest(t, started), readModelTest(t, started); one != "one" || two != "two" {
		t.Fatalf("unexpected models tested: %q, %q", one, two)
	}
	if err := c.CheckModels(t.Context(), nil); err == nil {
		t.Fatal("accepted a duplicate batch")
	}
	cancel()
	if err := readModelTest(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled check returned %v", err)
	}
	state := c.State()
	if state.ModelChecksRunning || state.ModelChecks[0].Status != "limited" ||
		state.ModelChecks[1] != last || state.ModelChecks[2].Status != "pending" || len(started) != 0 {
		t.Fatalf("cancel did not preserve results and stop further calls: %+v", state.ModelChecks)
	}
}

func TestEnrollmentChangeCancelsAndIsolatesModelChecks(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	setTestCatalog(t, c, "shared-name", "unstarted")
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	newEntered, newRelease := make(chan struct{}), make(chan struct{})
	defer close(release)
	defer close(newRelease)
	c.ops.TestModel = func(ctx context.Context, p connect.Profile) error {
		if p.Key != assigned.Key {
			close(newEntered)
			<-newRelease
			return modelCheckHTTPError(http.StatusForbidden)
		}
		if p.Model != "shared-name" {
			t.Error("old batch continued using the previous device key")
			return nil
		}
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- c.CheckModels(t.Context(), nil) }()
	readModelTest(t, entered)

	replacement := c.snapshot()
	replacement.Key += "-replacement"
	if err := c.persist(replacement); err != nil {
		t.Fatal(err)
	}
	readModelTest(t, canceled)
	if state := c.State(); state.ModelChecksRunning || len(state.ModelChecks) > 0 {
		t.Fatal("switching devices retained the previous model checks")
	}
	setTestCatalog(t, c, "shared-name")
	newDone := make(chan error, 1)
	go func() { newDone <- c.CheckModels(t.Context(), nil) }()
	readModelTest(t, newEntered)
	release <- struct{}{}
	if err := readModelTest(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("old batch should have been canceled, received %v", err)
	}
	if state := c.State(); !state.ModelChecksRunning || len(state.ModelChecks) != 1 || state.ModelChecks[0].Status != "running" {
		t.Fatalf("old batch stopped the replacement batch: %+v", state.ModelChecks)
	}
	newRelease <- struct{}{}
	if err := readModelTest(t, newDone); err != nil {
		t.Fatal(err)
	}
	if state := c.State(); state.ModelChecksRunning || len(state.ModelChecks) != 1 || state.ModelChecks[0].Status != "limited" {
		t.Fatalf("old batch's result polluted the replacement enrollment: %+v", state.ModelChecks)
	}
}
