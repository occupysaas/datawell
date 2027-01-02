package main

import (
	"encoding/base64"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/jobs"
	"github.com/databricks/databricks-sdk-go/service/workspace"
)

// This check needs a running DataWell with notebook execution enabled.
func TestDatabricksSDKGoJobs(t *testing.T) {
	host, token, user := os.Getenv("DATAWELL_LIVE_URL"), os.Getenv("DATAWELL_LIVE_TOKEN"), os.Getenv("DATAWELL_LIVE_USER")
	if host == "" || token == "" || user == "" {
		t.Skip("set DATAWELL_LIVE_URL, DATAWELL_LIVE_TOKEN and DATAWELL_LIVE_USER for the live SDK check")
	}
	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: host, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	name := "sdk-job-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	path := "/Users/" + user + "/" + name
	if err := w.Workspace.Import(ctx, workspace.Import{Path: path, Format: workspace.ImportFormatSource, Language: workspace.LanguagePython, Content: base64.StdEncoding.EncodeToString([]byte("# Databricks notebook source\nprint(1)\n"))}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Workspace.Delete(ctx, workspace.Delete{Path: path}); err != nil {
			t.Error(err)
		}
	}()
	job, err := w.Jobs.Create(ctx, jobs.CreateJob{Name: name, Tasks: []jobs.Task{{TaskKey: "one", NotebookTask: &jobs.NotebookTask{NotebookPath: path}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Jobs.DeleteByJobId(ctx, job.JobId); err != nil {
			t.Error(err)
		}
	}()
	run, err := w.Jobs.RunNowAndWait(ctx, jobs.RunNow{JobId: job.JobId})
	if err != nil {
		t.Fatal(err)
	}
	if run.State == nil || run.State.ResultState != jobs.RunResultStateSuccess {
		t.Errorf("unexpected run state: %v", run.State)
	}
}
