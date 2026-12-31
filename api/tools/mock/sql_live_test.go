package main

import (
	"os"
	"testing"

	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/sql"
)

// TestDatabricksSDKGoSQL runs SQL on a DataWell that has the runner, with Databricks' own
// Go library. It needs its address in DATAWELL_LIVE_URL and an administrator's token in
// DATAWELL_LIVE_TOKEN. DATAWELL_LIVE_SQL is a statement that gives 3 rows.
func TestDatabricksSDKGoSQL(t *testing.T) {
	host, token, statement := os.Getenv("DATAWELL_LIVE_URL"), os.Getenv("DATAWELL_LIVE_TOKEN"), os.Getenv("DATAWELL_LIVE_SQL")
	if host == "" || token == "" || statement == "" {
		t.Skip("set DATAWELL_LIVE_URL, DATAWELL_LIVE_TOKEN and DATAWELL_LIVE_SQL to run this check")
	}
	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: host, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	made, err := w.Warehouses.CreateAndWait(ctx, sql.CreateWarehouseRequest{Name: "from the library", ClusterSize: "2X-Small", AutoStopMins: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Warehouses.DeleteById(ctx, made.Id); err != nil {
			t.Error(err)
		}
	}()
	got, err := w.StatementExecution.ExecuteAndWait(ctx, sql.ExecuteStatementRequest{WarehouseId: made.Id, Statement: statement})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.State != sql.StatementStateSucceeded || got.Manifest.TotalRowCount != 3 || len(got.Result.DataArray) != 3 || len(got.Manifest.Schema.Columns) == 0 {
		t.Errorf("gives %+v, %+v, %+v", got.Status, got.Manifest, got.Result)
	}
	all, err := w.Warehouses.ListAll(ctx, sql.ListWarehousesRequest{})
	if err != nil || len(all) < 2 {
		t.Errorf("lists %d warehouses, %v", len(all), err)
	}
}
