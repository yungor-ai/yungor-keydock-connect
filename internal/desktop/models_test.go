package desktop

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
)

func TestModelSelectionSavesWithGatewayOffline(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	c.ops.ListModels = func(_ context.Context, p connect.Profile) ([]string, error) {
		if p != assigned {
			t.Fatal("model catalog was fetched for the wrong profile")
		}
		return []string{"alternative", assigned.Model}, nil
	}
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := c.State()
	if before.AssignedModel != assigned.Model || !slices.Equal(before.ModelOptions, []string{assigned.Model, "alternative"}) {
		t.Fatal("unexpected model options or assigned default")
	}

	c.ops.ListModels = func(context.Context, connect.Profile) ([]string, error) {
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
	c.ops.ListModels = func(context.Context, connect.Profile) ([]string, error) {
		t.Fatal("saving a local model refreshed the catalog")
		return nil, nil
	}
	c.ops.SetModel = c.ops.Apply
	if err := c.SelectModel(t.Context(), "alternative"); err != nil {
		t.Fatal(err)
	}
	after := c.State()
	if !after.Configured || after.Model != "alternative" || after.AssignedModel != assigned.Model || after.ModelOptionsError == "" ||
		!slices.Equal(after.ModelOptions, []string{assigned.Model, "alternative"}) {
		t.Fatal("local selection or cached catalog was lost while offline")
	}
}

func TestCatalogRefreshDoesNotBlockLocalSave(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	loading, finish := make(chan struct{}), make(chan struct{})
	c.ops.ListModels = func(context.Context, connect.Profile) ([]string, error) {
		close(loading)
		<-finish
		return []string{"alternative"}, nil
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
	c.ops.ListModels = func(context.Context, connect.Profile) ([]string, error) {
		close(loading)
		<-finish
		return []string{"expired-catalog-option"}, nil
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
	if after.ModelEnrollment == before || slices.Contains(after.ModelOptions, "expired-catalog-option") {
		t.Fatal("a catalog request from the old enrollment changed the new options")
	}
}
