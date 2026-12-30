package main

import (
	"encoding/base64"
	"os"
	"testing"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/workspace"
)

// TestDatabricksSDKGoWorkspace verifies step 7 of B1 against a live DataWell
// server using Databricks' own Go SDK: mkdirs, import, get-status, list,
// export, and delete. Skipped unless DATAWELL_LIVE_URL and DATAWELL_LIVE_TOKEN
// are set.
func TestDatabricksSDKGoWorkspace(t *testing.T) {
	host := os.Getenv("DATAWELL_LIVE_URL")
	token := os.Getenv("DATAWELL_LIVE_TOKEN")
	userEmail := os.Getenv("DATAWELL_LIVE_USER")
	if host == "" || token == "" || userEmail == "" {
		t.Skip("set DATAWELL_LIVE_URL, DATAWELL_LIVE_TOKEN, and DATAWELL_LIVE_USER to run live SDK check")
	}

	w, err := databricks.NewWorkspaceClient(&databricks.Config{
		Host:  host,
		Token: token,
	})
	if err != nil {
		t.Fatalf("NewWorkspaceClient: %v", err)
	}
	ctx := t.Context()
	folder := "/Users/" + userEmail + "/sdk-b1-check"
	nbPath := folder + "/demo"

	if err := w.Workspace.MkdirsByPath(ctx, folder); err != nil {
		t.Fatalf("Mkdirs: %v", err)
	}

	source := "# Databricks notebook source\nprint('hello from databricks-sdk-go')\n# COMMAND ----------\n# MAGIC %sql\n# MAGIC SELECT 1\n"
	if err := w.Workspace.Import(ctx, workspace.Import{
		Path:      nbPath,
		Format:    workspace.ImportFormatSource,
		Language:  workspace.LanguagePython,
		Content:   base64.StdEncoding.EncodeToString([]byte(source)),
		Overwrite: true,
	}); err != nil {
		t.Fatalf("Import: %v", err)
	}

	st, err := w.Workspace.GetStatusByPath(ctx, nbPath)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.ObjectType != workspace.ObjectTypeNotebook || st.Language != workspace.LanguagePython {
		t.Fatalf("unexpected status: %+v", st)
	}

	items, err := w.Workspace.ListAll(ctx, workspace.ListWorkspaceRequest{Path: folder})
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(items) != 1 || items[0].Path != nbPath {
		t.Fatalf("unexpected list items: %+v", items)
	}

	exp, err := w.Workspace.Export(ctx, workspace.ExportRequest{
		Path:   nbPath,
		Format: workspace.ExportFormatSource,
	})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(exp.Content)
	if err != nil {
		t.Fatalf("decode export: %v", err)
	}
	if string(decoded) != source {
		t.Fatalf("export mismatch:\ngot:\n%q\nwant:\n%q", string(decoded), source)
	}

	expJup, err := w.Workspace.Export(ctx, workspace.ExportRequest{
		Path:   nbPath,
		Format: workspace.ExportFormatJupyter,
	})
	if err != nil {
		t.Fatalf("Export JUPYTER: %v", err)
	}
	if expJup.FileType != "ipynb" {
		t.Fatalf("unexpected jupyter file_type: %q", expJup.FileType)
	}
	if err := w.Workspace.Import(ctx, workspace.Import{
		Path:      folder + "/demo_jup",
		Format:    workspace.ImportFormatJupyter,
		Content:   expJup.Content,
		Overwrite: true,
	}); err != nil {
		t.Fatalf("Import JUPYTER: %v", err)
	}

	if err := w.Workspace.Delete(ctx, workspace.Delete{
		Path:      folder,
		Recursive: true,
	}); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := w.Workspace.GetStatusByPath(ctx, nbPath); err == nil {
		t.Fatal("expected deleted notebook to return error")
	}
}
