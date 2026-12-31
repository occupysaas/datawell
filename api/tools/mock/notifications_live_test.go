package main

import (
	"os"
	"testing"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/settings"
)

// TestDatabricksSDKGoNotificationDestinations makes, changes, lists and deletes each
// type with Databricks' own library. It needs a running DataWell with
// DATAWELL_ENCRYPTION_KEY, and an administrator's token in DATAWELL_LIVE_TOKEN.
func TestDatabricksSDKGoNotificationDestinations(t *testing.T) {
	host, token := os.Getenv("DATAWELL_LIVE_URL"), os.Getenv("DATAWELL_LIVE_TOKEN")
	if host == "" || token == "" {
		t.Skip("set DATAWELL_LIVE_URL and DATAWELL_LIVE_TOKEN to run this check")
	}
	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: host, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for kind, config := range map[settings.DestinationType]settings.Config{
		settings.DestinationTypeEmail:   {Email: &settings.EmailConfig{Addresses: []string{"team@example.com"}}},
		settings.DestinationTypeSlack:   {Slack: &settings.SlackConfig{Url: "https://hooks.example.com/abc"}},
		settings.DestinationTypeWebhook: {GenericWebhook: &settings.GenericWebhookConfig{Url: "https://hooks.example.com/abc", Username: "ada", Password: "secret"}},
	} {
		made, err := w.NotificationDestinations.Create(ctx, settings.CreateNotificationDestinationRequest{DisplayName: "sdk", Config: &config})
		if err != nil || made.DestinationType != kind {
			t.Fatalf("%s: %+v, %v", kind, made, err)
		}
		if _, err := w.NotificationDestinations.Update(ctx, settings.UpdateNotificationDestinationRequest{Id: made.Id, DisplayName: "sdk 2", Config: &config}); err != nil {
			t.Errorf("%s: change: %v", kind, err)
		}
		got, err := w.NotificationDestinations.GetById(ctx, made.Id)
		if err != nil || got.DisplayName != "sdk 2" || got.Config == nil {
			t.Errorf("%s: read: %+v, %v", kind, got, err)
		}
		if kind == settings.DestinationTypeWebhook && (!got.Config.GenericWebhook.UrlSet || got.Config.GenericWebhook.Password != "") {
			t.Errorf("webhook = %+v", got.Config.GenericWebhook)
		}
		all, err := w.NotificationDestinations.ListAll(ctx, settings.ListNotificationDestinationsRequest{PageSize: 1})
		found := false
		for _, d := range all {
			found = found || d.Id == made.Id
		}
		if err != nil || !found {
			t.Errorf("%s isn't in the list: %v", kind, err)
		}
		if err := w.NotificationDestinations.DeleteById(ctx, made.Id); err != nil {
			t.Errorf("%s: delete: %v", kind, err)
		}
	}
}
