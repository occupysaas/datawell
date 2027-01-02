package main

import (
	"encoding/base64"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/apierr"
	"github.com/databricks/databricks-sdk-go/service/workspace"
)

// TestDatabricksSDKGoSecrets does all operations for secrets with Databricks' own library.
// It needs a running DataWell with DATAWELL_ENCRYPTION_KEY, and an administrator's token.
func TestDatabricksSDKGoSecrets(t *testing.T) {
	host, token := os.Getenv("DATAWELL_LIVE_URL"), os.Getenv("DATAWELL_LIVE_TOKEN")
	if host == "" || token == "" {
		t.Skip("set DATAWELL_LIVE_URL and DATAWELL_LIVE_TOKEN to run this check")
	}
	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: host, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx, scope := t.Context(), "sdk-"+strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: scope}); err != nil {
		t.Fatal(err)
	}
	if err := w.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: scope}); !errors.Is(err, apierr.ErrResourceAlreadyExists) {
		t.Errorf("the same name again gives %v", err)
	}
	if scopes, err := w.Secrets.ListScopesAll(ctx); err != nil || len(scopes) == 0 {
		t.Errorf("scopes = %v, %v", scopes, err)
	}
	if err := w.Secrets.PutSecret(ctx, workspace.PutSecret{Scope: scope, Key: "k", StringValue: "made up"}); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Secrets.GetSecret(ctx, workspace.GetSecretRequest{Scope: scope, Key: "k"}); err != nil || got.Value != base64.StdEncoding.EncodeToString([]byte("made up")) {
		t.Errorf("secret = %+v, %v", got, err)
	}
	if list, err := w.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: scope}); err != nil || len(list) != 1 || list[0].Key != "k" {
		t.Errorf("secrets = %v, %v", list, err)
	}
	if err := w.Secrets.PutAcl(ctx, workspace.PutAcl{Scope: scope, Principal: "users", Permission: workspace.AclPermissionRead}); err != nil {
		t.Error(err)
	}
	if got, err := w.Secrets.GetAcl(ctx, workspace.GetAclRequest{Scope: scope, Principal: "users"}); err != nil || got.Permission != workspace.AclPermissionRead {
		t.Errorf("access = %+v, %v", got, err)
	}
	if list, err := w.Secrets.ListAclsAll(ctx, workspace.ListAclsRequest{Scope: scope}); err != nil || len(list) != 2 {
		t.Errorf("access = %v, %v", list, err)
	}
	if err := w.Secrets.DeleteAcl(ctx, workspace.DeleteAcl{Scope: scope, Principal: "users"}); err != nil {
		t.Error(err)
	}
	if err := w.Secrets.DeleteSecret(ctx, workspace.DeleteSecret{Scope: scope, Key: "k"}); err != nil {
		t.Error(err)
	}
	if err := w.Secrets.DeleteScope(ctx, workspace.DeleteScope{Scope: scope}); err != nil {
		t.Error(err)
	}
	if _, err := w.Secrets.GetSecret(ctx, workspace.GetSecretRequest{Scope: scope, Key: "k"}); !errors.Is(err, apierr.ErrNotFound) {
		t.Errorf("after deleting: %v", err)
	}
}
