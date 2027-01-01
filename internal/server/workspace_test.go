package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/workspace"
)

const (
	wsCompat = "/api/2.0/workspace/"
	wsNative = "/datawell/1/workspace/"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func mustUnb64(t *testing.T, v any) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(v.(string))
	if err != nil {
		t.Fatalf("base64 decode %v: %v", v, err)
	}
	return string(raw)
}

func importJSON(path, format, lang, raw string, overwrite bool) string {
	m := map[string]any{
		"path":      path,
		"content":   b64(raw),
		"overwrite": overwrite,
	}
	if format != "" {
		m["format"] = format
	}
	if lang != "" {
		m["language"] = lang
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestWorkspaceFoldersPathsAndSystemRoots(t *testing.T) {
	t.Parallel()
	s, ada, mei, noam, _ := newPeopleSite(t)
	robot, _, appID := s.robot(ada)

	// Root and /Users are always visible; /Shared is readable by everyone.
	root := mei.want(200, "GET", wsCompat+"get-status?path=/", "")
	strict[compatible.WorkspaceObjectInfo](root)
	equal(t, "root type", root.at("object_type"), "DIRECTORY")
	equal(t, "root path", root.at("path"), "/")
	rootID := number(root.at("object_id"))

	usersRoot := mei.want(200, "GET", wsCompat+"get-status?path=/Users", "")
	usersID := number(usersRoot.at("object_id"))

	// / and /Users are NOT objects (no row in objects), so nobody — not even an
	// administrator — can view or attach permissions on them via A1.
	ada.want(404, "GET", "/api/2.0/permissions/directories/"+rootID, "")
	ada.want(404, "GET", "/api/2.0/permissions/directories/"+usersID, "")
	ada.want(404, "PATCH", "/api/2.0/permissions/directories/"+rootID, `{"access_control_list":[{"group_name":"users","permission_level":"CAN_EDIT"}]}`)
	ada.want(404, "PATCH", "/api/2.0/permissions/directories/"+usersID, `{"access_control_list":[{"group_name":"users","permission_level":"CAN_EDIT"}]}`)

	// /Shared IS an object with CAN_READ for everyone; only admins can change
	// its permissions, and everyone always keeps at least CAN_READ even on PUT.
	sharedRoot := mei.want(200, "GET", wsCompat+"get-status?path=/Shared", "")
	sharedID := number(sharedRoot.at("object_id"))
	sharedPermPath := "/api/2.0/permissions/directories/" + sharedID
	ada.want(200, "GET", sharedPermPath, "")
	// Granting Mei CAN_MANAGE on /Shared still does NOT let her modify /Shared permissions.
	ada.want(200, "PATCH", sharedPermPath, `{"access_control_list":[{"user_name":"mei@example.com","permission_level":"CAN_MANAGE"}]}`)
	mei.want(403, "PUT", sharedPermPath, `{"access_control_list":[]}`)
	mei.want(403, "PATCH", sharedPermPath, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	// Admin PUT with empty ACL still keeps everyone (users) with CAN_READ on /Shared!
	ada.want(200, "PUT", sharedPermPath, `{"access_control_list":[]}`)
	noam.want(200, "GET", wsCompat+"get-status?path=/Shared", "")
	mei.want(200, "GET", wsCompat+"get-status?path=/Shared", "")

	// /Workspace/... normalizes identically to /..., trailing '/' is ignored.
	wsRoot := mei.want(200, "GET", wsCompat+"get-status?path=/Workspace", "")
	equal(t, "/Workspace path", wsRoot.at("path"), "/")
	wsRootSlash := mei.want(200, "GET", wsCompat+"get-status?path=/Workspace/", "")
	equal(t, "/Workspace/ path", wsRootSlash.at("path"), "/")
	sharedSlash := mei.want(200, "GET", wsCompat+"get-status?path=/Shared/", "")
	equal(t, "/Shared/ path", sharedSlash.at("path"), "/Shared")

	// Nothing in '/' can be named 'Workspace'.
	ada.want(400, "POST", wsCompat+"mkdirs", `{"path":"/Workspace/Workspace"}`)
	ada.want(400, "POST", wsCompat+"import", importJSON("/Workspace/Workspace", "SOURCE", "PYTHON", "x = 1\n", false))

	// Listing / shows Shared and Users.
	top := mei.want(200, "GET", wsCompat+"list?path=/", "")
	strict[compatible.WorkspaceListResponse](top)
	equal(t, "top folders", top.texts(top.at("objects"), "path"), "/Shared, /Users")

	// Listing /Users lazily creates Mei's home folder and hides others.
	meiUsers := mei.want(200, "GET", wsCompat+"list?path=/Users", "")
	equal(t, "mei sees only own home", meiUsers.texts(meiUsers.at("objects"), "path"), "/Users/mei@example.com")

	// Administrator sees all home folders in /Users.
	adaUsers := ada.want(200, "GET", wsCompat+"list?path=/Users", "")
	if !strings.Contains(adaUsers.texts(adaUsers.at("objects"), "path"), "/Users/mei@example.com") {
		t.Errorf("admin did not see mei's home folder in /Users: %v", adaUsers.texts(adaUsers.at("objects"), "path"))
	}

	// Service account gets /Users/<application_id>.
	robotUsers := robot.want(200, "GET", wsCompat+"list?path=/Users", "")
	equal(t, "robot sees own home", robotUsers.texts(robotUsers.at("objects"), "path"), "/Users/"+appID)

	// Noam doesn't see Mei's or robot's home folders; direct probe returns 404 identical to missing.
	hiddenMsg := noam.want(404, "GET", wsCompat+"get-status?path=/Users/mei@example.com", "").at("message")
	missingMsg := noam.want(404, "GET", wsCompat+"get-status?path=/Users/nobody@example.com", "").at("message")
	equal(t, "hidden matches missing", hiddenMsg, missingMsg)

	// Path through a hidden folder gives 404 for mkdirs and imports before saying
	// anything about what exists there, and /Users/<hidden> matches /Users/<missing>.
	mei.want(200, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/private_nb", "SOURCE", "PYTHON", "x = 1\n", false))
	mkdirHidden := noam.want(404, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/private_nb"}`).at("message")
	equal(t, "mkdirs on hidden notebook matches missing", mkdirHidden, missingMsg)
	noam.want(404, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/private_nb/child"}`)
	noam.want(404, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/newsub"}`)
	noam.want(404, "POST", wsCompat+"mkdirs", `{"path":"/Users/nobody@example.com/newsub"}`)
	noam.want(404, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/private_nb", "SOURCE", "PYTHON", "x = 2\n", false))
	noam.want(404, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/brand_new", "SOURCE", "PYTHON", "x = 2\n", false))
	noam.want(404, "POST", wsCompat+"import", importJSON("/Users/nobody@example.com/brand_new", "SOURCE", "PYTHON", "x = 2\n", false))
	// Direct child under /Users: hidden and missing both answer 403 (zero email oracle).
	noam.want(403, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com"}`)
	noam.want(403, "POST", wsCompat+"mkdirs", `{"path":"/Users/nobody@example.com"}`)
	noam.want(403, "POST", wsCompat+"import", importJSON("/Users/mei@example.com", "SOURCE", "PYTHON", "x = 1\n", false))
	noam.want(403, "POST", wsCompat+"import", importJSON("/Users/nobody@example.com", "SOURCE", "PYTHON", "x = 1\n", false))
	mei.want(200, "POST", wsCompat+"delete", `{"path":"/Users/mei@example.com/private_nb"}`)

	// New top-level items in / are administrators only; hidden and non-existent
	// top-level paths must return identical status codes (no existence oracle in /).
	mei.want(403, "POST", wsCompat+"mkdirs", `{"path":"/TeamA"}`)
	ada.want(200, "POST", wsCompat+"mkdirs", `{"path":"/TeamA/sub/leaf"}`)
	ada.want(200, "POST", wsCompat+"import", importJSON("/RootPrivateNb", "SOURCE", "PYTHON", "x = 1\n", false))
	equal(t, "leaf exists for admin", ada.want(200, "GET", wsCompat+"get-status?path=/Workspace/TeamA/sub/leaf", "").at("path"), "/TeamA/sub/leaf")
	mei.want(404, "GET", wsCompat+"get-status?path=/TeamA", "")
	// Direct children of /: hidden folder, hidden notebook, and missing all answer 403.
	mei.want(403, "POST", wsCompat+"mkdirs", `{"path":"/TeamA"}`)
	mei.want(403, "POST", wsCompat+"mkdirs", `{"path":"/RootPrivateNb"}`)
	mei.want(403, "POST", wsCompat+"mkdirs", `{"path":"/DoesNotExist"}`)
	mei.want(403, "POST", wsCompat+"import", importJSON("/TeamA", "SOURCE", "PYTHON", "x = 1\n", false))
	mei.want(403, "POST", wsCompat+"import", importJSON("/RootPrivateNb", "SOURCE", "PYTHON", "x = 1\n", false))
	mei.want(403, "POST", wsCompat+"import", importJSON("/DoesNotExist", "SOURCE", "PYTHON", "x = 1\n", false))
	// Paths below hidden vs missing top-level folders all answer 404.
	mei.want(404, "POST", wsCompat+"mkdirs", `{"path":"/TeamA/sub"}`)
	mei.want(404, "POST", wsCompat+"mkdirs", `{"path":"/RootPrivateNb/sub"}`)
	mei.want(404, "POST", wsCompat+"mkdirs", `{"path":"/DoesNotExist/sub"}`)
	mei.want(404, "POST", wsCompat+"import", importJSON("/TeamA/nb", "SOURCE", "PYTHON", "x = 1\n", false))
	mei.want(404, "POST", wsCompat+"import", importJSON("/DoesNotExist/nb", "SOURCE", "PYTHON", "x = 1\n", false))
	adaShared := ada.want(200, "GET", wsNative+"shared", "")
	if strings.Contains(adaShared.texts(adaShared.at("objects"), "path"), "/TeamA") {
		t.Errorf("top-level folder /TeamA should not appear in /shared: %v", adaShared.texts(adaShared.at("objects"), "path"))
	}

	// Nobody can create arbitrary entries directly in /Users or delete/move system roots.
	ada.want(403, "POST", wsCompat+"mkdirs", `{"path":"/Users/arbitrary"}`)
	for _, sysPath := range []string{"/", "/Users", "/Shared"} {
		ada.want(400, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q,"recursive":true}`, sysPath))
	}
	for _, sysID := range []string{rootID, usersID, sharedID} {
		ada.want(400, "POST", wsNative+"objects/"+sysID+"/move", `{"destinationPath":"/MovedRoot"}`)
	}

	// Names are case-sensitive; invalid segments and consecutive slashes are rejected.
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/Alpha"}`)
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/alpha"}`)
	homeList := mei.want(200, "GET", wsCompat+"list?path=/Users/mei@example.com/", "")
	equal(t, "case-sensitive folders", homeList.texts(homeList.at("objects"), "path"), "/Users/mei@example.com/Alpha, /Users/mei@example.com/alpha")

	// Existing folder mkdirs is idempotent.
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/Alpha"}`)

	for _, badPath := range []string{
		"",
		"//",
		"/Workspace//",
		"relative/path",
		"/Users/mei@example.com/..",
		"/Users/mei@example.com/.",
		"/Users/mei@example.com//double",
		"/Users/mei@example.com/Alpha//",
		"/Users/mei@example.com/bad\x01name",
		"/Users/mei@example.com/bidi\u202ename",
		"/Users/mei@example.com/" + strings.Repeat("a", 256),
	} {
		mei.want(400, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, badPath))
	}
}

func TestWorkspaceImportExportFormatsAndLimits(t *testing.T) {
	t.Parallel()
	_, ada, mei, _, _ := newPeopleSite(t)

	// SOURCE round-trip including multi-language magic cells, CRLF, and U+0000.
	nbPath := "/Users/mei@example.com/etl"
	pySrc := "# Databricks notebook source\r\nx = \"nul:\x00\"\r\n# COMMAND ----------\r\n# MAGIC %sql\r\n# MAGIC SELECT 1\r\n"
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", pySrc, false))

	st := mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	strict[compatible.WorkspaceObjectInfo](st)
	equal(t, "kind", st.at("object_type"), "NOTEBOOK")
	equal(t, "language", st.at("language"), "PYTHON")
	origID := number(st.at("object_id"))
	origCreated := st.at("created_at")

	exp := mei.want(200, "GET", wsCompat+"export?format=SOURCE&path="+url.QueryEscape(nbPath), "")
	strict[compatible.WorkspaceExportResponse](exp)
	equal(t, "file_type", exp.at("file_type"), "py")
	wantNormalized := "# Databricks notebook source\nx = \"nul:\x00\"\n# COMMAND ----------\n# MAGIC %sql\n# MAGIC SELECT 1\n"
	equal(t, "source round-trip", mustUnb64(t, exp.at("content")), wantNormalized)

	// AUTO on export behaves as SOURCE.
	expAuto := mei.want(200, "GET", wsCompat+"export?format=AUTO&path="+url.QueryEscape(nbPath), "")
	equal(t, "auto export equals source", mustUnb64(t, expAuto.at("content")), wantNormalized)

	// Existing path without overwrite -> RESOURCE_ALREADY_EXISTS.
	errExists := mei.want(400, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "y = 2", false))
	equal(t, "error_code", errExists.at("error_code"), "RESOURCE_ALREADY_EXISTS")

	// Overwrite preserves object_id, created_at, and permissions, while advancing version.
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "# Databricks notebook source\ny = 2\n", true))
	st2 := mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	equal(t, "id preserved", number(st2.at("object_id")), origID)
	equal(t, "created_at preserved", st2.at("created_at"), origCreated)

	// Cannot overwrite a folder or mkdirs over a notebook.
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/dir1"}`)
	mei.want(400, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/dir1", "SOURCE", "PYTHON", "x = 1\n", true))
	mei.want(400, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, nbPath))

	// AUTO: detects SOURCE from Databricks header and JUPYTER from nbformat 4 JSON.
	autoNb := "/Users/mei@example.com/auto_sql"
	mei.want(200, "POST", wsCompat+"import", importJSON(autoNb, "AUTO", "", "-- Databricks notebook source\nSELECT 42\n", false))
	equal(t, "auto notebook type", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(autoNb), "").at("object_type"), "NOTEBOOK")
	equal(t, "auto notebook lang", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(autoNb), "").at("language"), "SQL")

	// AUTO refuses unsupported file names.
	mei.want(400, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/notes.csv", "AUTO", "", "a,b\n1,2\n", false))

	// Source -> Jupyter keeps the same cells and returns valid nbformat v4 with file_type=ipynb.
	expJupFromSrc := mei.want(200, "GET", wsCompat+"export?format=JUPYTER&path="+url.QueryEscape(nbPath), "")
	equal(t, "jupyter file_type", expJupFromSrc.at("file_type"), "ipynb")
	var jupDoc map[string]any
	if err := json.Unmarshal([]byte(mustUnb64(t, expJupFromSrc.at("content"))), &jupDoc); err != nil {
		t.Fatalf("Source -> Jupyter invalid JSON: %v", err)
	}
	equal(t, "nbformat major", jupDoc["nbformat"], float64(4))

	// Jupyter -> Jupyter preserves exact cells, IDs, metadata, attachments, outputs, unknown fields, and U+0000.
	jupRaw := `{"nbformat":4,"nbformat_minor":5,"metadata":{"language_info":{"name":"python"},"custom":{"k":1}},"cells":[{"id":"md-1","cell_type":"markdown","metadata":{"tags":["intro"]},"attachments":{"a.png":{"image/png":"AAAA"}},"source":["# Hi\n","There"]},{"id":"code-1","cell_type":"code","execution_count":3,"metadata":{},"outputs":[{"output_type":"stream","name":"stdout","text":["<script>alert(1)</script>\n"]}],"source":"x = \"nul:\u0000\""}]}`
	jupPath := "/Users/mei@example.com/jup_nb"
	mei.want(200, "POST", wsCompat+"import", importJSON(jupPath, "AUTO", "", jupRaw, false))
	equal(t, "auto jupyter lang", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(jupPath), "").at("language"), "PYTHON")
	expJup := mei.want(200, "GET", wsCompat+"export?format=JUPYTER&path="+url.QueryEscape(jupPath), "")
	equal(t, "jupyter round-trip exact", mustUnb64(t, expJup.at("content")), jupRaw)
	// Exporting a Jupyter notebook with attachments to SOURCE is refused with the 1-based cell number.
	attErr := mei.want(400, "GET", wsCompat+"export?format=SOURCE&path="+url.QueryEscape(jupPath), "")
	if !strings.Contains(attErr.at("message").(string), "cell 1") {
		t.Errorf("attachment export error = %v, want cell 1", attErr.at("message"))
	}

	// Jupyter -> Source omits outputs cleanly; raw cell and separator-like line are refused with cell number.
	jupClean := `{"nbformat":4,"nbformat_minor":5,"metadata":{"language_info":{"name":"python"}},"cells":[{"id":"c1","cell_type":"code","execution_count":1,"metadata":{},"outputs":[{"output_type":"stream","name":"stdout","text":["secret-output"]}],"source":["a = 1\n","b = 2"]}]}`
	jupCleanPath := "/Users/mei@example.com/jup_clean"
	mei.want(200, "POST", wsCompat+"import", importJSON(jupCleanPath, "JUPYTER", "", jupClean, false))
	expSrcFromJup := mei.want(200, "GET", wsCompat+"export?format=SOURCE&path="+url.QueryEscape(jupCleanPath), "")
	gotSrcFromJup := mustUnb64(t, expSrcFromJup.at("content"))
	equal(t, "jupyter to source omits outputs", gotSrcFromJup, "# Databricks notebook source\na = 1\nb = 2\n")

	jupRawCell := `{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[{"id":"c1","cell_type":"code","execution_count":null,"metadata":{},"outputs":[],"source":"x=1"},{"id":"c2","cell_type":"raw","metadata":{},"source":"raw"}]}`
	mei.want(200, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/jup_raw", "JUPYTER", "PYTHON", jupRawCell, false))
	rawCellErr := mei.want(400, "GET", wsCompat+"export?format=SOURCE&path=/Users/mei@example.com/jup_raw", "")
	if !strings.Contains(rawCellErr.at("message").(string), "cell 2") {
		t.Errorf("raw cell export error = %v, want cell 2", rawCellErr.at("message"))
	}

	jupSepCell := `{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[{"id":"c1","cell_type":"code","execution_count":null,"metadata":{},"outputs":[],"source":"x=1\n# COMMAND ----------\ny=2"}]}`
	mei.want(200, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/jup_sep", "JUPYTER", "PYTHON", jupSepCell, false))
	sepCellErr := mei.want(400, "GET", wsCompat+"export?format=SOURCE&path=/Users/mei@example.com/jup_sep", "")
	if !strings.Contains(sepCellErr.at("message").(string), "cell 1") {
		t.Errorf("separator cell export error = %v, want cell 1", sepCellErr.at("message"))
	}

	// RAW needs a file name. Other unsupported formats are refused by name.
	for _, fmtName := range []string{"RAW", "DBC", "HTML", "R_MARKDOWN"} {
		resp := mei.want(400, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/u_"+fmtName, fmtName, "PYTHON", "x=1", false))
		if !strings.Contains(resp.at("message").(string), fmtName) {
			t.Errorf("import format %s message = %v, want format name", fmtName, resp.at("message"))
		}
		expErr := mei.want(400, "GET", wsCompat+"export?format="+fmtName+"&path="+url.QueryEscape(nbPath), "")
		if !strings.Contains(expErr.at("message").(string), fmtName) {
			t.Errorf("export format %s message = %v, want format name", fmtName, expErr.at("message"))
		}
	}

	// Omitted format defaults to SOURCE and requires language.
	mei.want(400, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/nolang", "", "", "x=1", false))

	// Content exceeding 10 MiB after decoding is refused with 413 (15 MiB request cap on import).
	tooBig := "# Databricks notebook source\n# " + strings.Repeat("A", (10<<20)+1)
	mei.want(413, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/big_nb", "SOURCE", "PYTHON", tooBig, false))

	// notebooks_modified_after is inclusive (>=) for notebooks and always includes folders.
	modMs := int64(st2.at("modified_at").(float64))
	atExact := mei.want(200, "GET", fmt.Sprintf("%slist?path=%s&notebooks_modified_after=%d", wsCompat, url.QueryEscape("/Users/mei@example.com"), modMs), "")
	if !strings.Contains(atExact.texts(atExact.at("objects"), "path"), nbPath) {
		t.Errorf("exact notebooks_modified_after excluded %s", nbPath)
	}
	futureMs := time.Now().Add(time.Hour).UnixMilli()
	filtered := mei.want(200, "GET", fmt.Sprintf("%slist?path=%s&notebooks_modified_after=%d", wsCompat, url.QueryEscape("/Users/mei@example.com"), futureMs), "")
	if strings.Contains(filtered.texts(filtered.at("objects"), "path"), nbPath) {
		t.Errorf("future notebooks_modified_after still included %s", nbPath)
	}
	if !strings.Contains(filtered.texts(filtered.at("objects"), "path"), "/Users/mei@example.com/dir1") {
		t.Errorf("future notebooks_modified_after hid folder dir1")
	}

	// Output/content endpoints always answer application/json (Rule 2).
	req, _ := http.NewRequestWithContext(t.Context(), "GET", ada.site.url+wsCompat+"export?format=SOURCE&path="+url.QueryEscape(nbPath), nil)
	res, err := mei.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("export Content-Type = %q, want application/json", ct)
	}
}

func TestWorkspacePermissionsEveryLevelSharedAndDeactivated(t *testing.T) {
	t.Parallel()
	s, ada, mei, noam, _ := newPeopleSite(t)
	robot, _, appID := s.robot(ada)
	stranger := s.anonymous()

	// Mei creates a private folder and notebook.
	folderPath := "/Users/mei@example.com/secret_proj"
	nbPath := folderPath + "/analysis"
	mei.want(200, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, folderPath))
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "# Databricks notebook source\nv = 1\n", false))

	nbInfo := mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	nbID := number(nbInfo.at("object_id"))
	folderInfo := mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(folderPath), "")
	folderID := number(folderInfo.at("object_id"))

	// Stranger gets 401 on every endpoint.
	stranger.want(401, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	stranger.want(401, "GET", wsCompat+"list?path="+url.QueryEscape(folderPath), "")
	stranger.want(401, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "")
	stranger.want(401, "POST", wsCompat+"mkdirs", `{"path":"/x"}`)
	stranger.want(401, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "x=1", true))
	stranger.want(401, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))
	stranger.want(401, "GET", wsNative+"shared", "")
	stranger.want(401, "GET", wsNative+"objects/"+nbID+"/versions", "")
	stranger.want(401, "GET", wsNative+"objects/"+nbID+"/versions/1", "")
	stranger.want(401, "PUT", wsNative+"objects/"+nbID+"/content", `{"baseVersion":1,"content":"eD0x"}`)
	stranger.want(401, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{"baseVersion":1}`)
	stranger.want(401, "POST", wsNative+"objects/"+nbID+"/move", `{"destinationPath":"/Shared/x"}`)

	// Noam has no right yet -> 404 everywhere.
	noam.want(404, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	noam.want(404, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "")
	noam.want(404, "GET", wsNative+"objects/"+nbID+"/versions", "")
	noam.want(404, "GET", wsNative+"objects/"+nbID+"/versions/1", "")
	noam.want(404, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("x=2")))
	noam.want(404, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))

	// Share ONLY the notebook (not its parent folder!) with Noam at CAN_READ.
	permPath := "/api/2.0/permissions/notebooks/" + nbID
	strict[compatible.IamObjectPermissions](mei.want(200, "GET", permPath, ""))
	strict[compatible.IamGetPermissionLevelsResponse](mei.want(200, "GET", permPath+"/permissionLevels", ""))
	mei.want(200, "PATCH", permPath, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_READ"}]}`)

	// Noam can open the notebook directly by path, while its parent folder stays hidden (404),
	// mkdirs below the hidden folder also gives 404, AND it appears in GET /datawell/1/workspace/shared!
	noam.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	noam.want(200, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "")
	noam.want(200, "GET", wsCompat+"list?path="+url.QueryEscape(nbPath), "")
	noam.want(404, "GET", wsCompat+"get-status?path="+url.QueryEscape(folderPath), "")
	noam.want(404, "GET", wsCompat+"list?path="+url.QueryEscape(folderPath), "")
	noam.want(404, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, nbPath))
	noam.want(404, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, folderPath+"/new_dir"))
	noam.want(404, "POST", wsCompat+"import", importJSON(folderPath+"/new_nb", "SOURCE", "PYTHON", "x=1\n", false))
	shared := noam.want(200, "GET", wsNative+"shared", "")
	strict[api.WorkspaceSharedList](shared)
	equal(t, "shared list contains notebook", shared.texts(shared.at("objects"), "path"), nbPath)

	// Seeing old versions requires CAN_EDIT: at CAN_READ (and CAN_RUN), versions endpoints return 403!
	noam.want(403, "GET", wsNative+"objects/"+nbID+"/versions", "")
	noam.want(403, "GET", wsNative+"objects/"+nbID+"/versions/1", "")

	// At CAN_READ: save, overwrite, restore, move, delete, and permissions management are 403.
	noam.want(403, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("v = 2")))
	noam.want(403, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "v = 2", true))
	noam.want(403, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{"baseVersion":1}`)
	noam.want(403, "POST", wsNative+"objects/"+nbID+"/move", `{"destinationPath":"/Users/noam@example.com/stolen"}`)
	noam.want(403, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))
	noam.want(403, "GET", permPath, "")

	// At CAN_RUN: still cannot read old versions, save, move, or delete (403).
	mei.want(200, "PATCH", permPath, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_RUN"}]}`)
	noam.want(403, "GET", wsNative+"objects/"+nbID+"/versions", "")
	noam.want(403, "GET", wsNative+"objects/"+nbID+"/versions/1", "")
	noam.want(403, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("v = 2")))
	noam.want(403, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))

	// At CAN_EDIT: can view old versions, save, and restore; still cannot delete/move/manage permissions (403).
	mei.want(200, "PATCH", permPath, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	noam.want(200, "GET", wsNative+"objects/"+nbID+"/versions", "")
	noam.want(200, "GET", wsNative+"objects/"+nbID+"/versions/1", "")
	saved := noam.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nv = 2\n")))
	strict[api.WorkspaceSaveResponse](saved)
	equal(t, "version after edit", number(saved.at("version")), "2")
	noam.want(403, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))
	noam.want(403, "POST", wsNative+"objects/"+nbID+"/move", `{"destinationPath":"/Users/noam@example.com/moved"}`)
	noam.want(403, "GET", permPath, "")

	// At CAN_MANAGE on ONLY the notebook (parent folder still hidden):
	// Noam sees who else can open it (including inherited grants from hidden folders),
	// but A1 leaves out inherited_from_object for the hidden folder!
	mei.want(200, "PATCH", permPath, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	noamPerms := noam.want(200, "GET", permPath, "")
	strict[compatible.IamObjectPermissions](noamPerms)
	foundMeiInherited := false
	for _, entry := range noamPerms.at("access_control_list").([]any) {
		em := entry.(map[string]any)
		if em["user_name"] != "mei@example.com" {
			continue
		}
		for _, perm := range em["all_permissions"].([]any) {
			pm := perm.(map[string]any)
			if pm["inherited"] == true {
				foundMeiInherited = true
				if _, leaked := pm["inherited_from_object"]; leaked {
					t.Errorf("hidden ancestor folder leaked to Noam in inherited_from_object: %v", pm)
				}
			}
		}
	}
	if !foundMeiInherited {
		t.Errorf("Noam managing shared notebook did not see Mei's inherited folder access: %v", noamPerms.at("access_control_list"))
	}
	// Mei CAN see the folder, so Mei DOES see inherited_from_object!
	meiPerms := mei.want(200, "GET", permPath, "")
	foundMeiSource := false
	for _, entry := range meiPerms.at("access_control_list").([]any) {
		em := entry.(map[string]any)
		if em["user_name"] != "mei@example.com" {
			continue
		}
		for _, perm := range em["all_permissions"].([]any) {
			pm := perm.(map[string]any)
			if pm["inherited"] == true && pm["inherited_from_object"] != nil {
				foundMeiSource = true
			}
		}
	}
	if !foundMeiSource {
		t.Errorf("Mei did not see inherited_from_object for her own visible folder: %v", meiPerms.at("access_control_list"))
	}

	// Granting CAN_MANAGE on the folder inherits down to the notebook for the service account!
	mei.want(200, "PATCH", "/api/2.0/permissions/directories/"+folderID, fmt.Sprintf(`{"access_control_list":[{"service_principal_name":%q,"permission_level":"CAN_MANAGE"}]}`, appID))
	robot.want(200, "GET", permPath, "")
	robot.want(200, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, folderPath+"/from_robot"))

	// Administrator can see and manage everything (including /Shared).
	ada.want(200, "GET", permPath, "")
	ada.want(200, "POST", wsCompat+"import", importJSON("/Shared/handbook", "SOURCE", "PYTHON", "# Databricks notebook source\n# MAGIC %md\n# MAGIC Welcome\n", false))
	mei.want(200, "GET", wsCompat+"export?path=/Shared/handbook", "")
	mei.want(403, "POST", wsCompat+"import", importJSON("/Shared/handbook", "SOURCE", "PYTHON", "hacked", true))

	// Turning Noam's account off immediately blocks ALL 12 workspace operations (401).
	noamID := s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'")
	s.deactivate(noamID)
	noam.want(401, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	noam.want(401, "GET", wsCompat+"list?path="+url.QueryEscape(folderPath), "")
	noam.want(401, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "")
	noam.want(401, "POST", wsCompat+"mkdirs", `{"path":"/Users/noam@example.com/nope"}`)
	noam.want(401, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "x=1\n", true))
	noam.want(401, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, nbPath))
	noam.want(401, "GET", wsNative+"shared", "")
	noam.want(401, "POST", wsNative+"objects/"+nbID+"/move", `{"destinationPath":"/Shared/nope"}`)
	noam.want(401, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":2,"content":%q}`, b64("x=1\n")))
	noam.want(401, "GET", wsNative+"objects/"+nbID+"/versions", "")
	noam.want(401, "GET", wsNative+"objects/"+nbID+"/versions/1", "")
	noam.want(401, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{"baseVersion":2}`)
}

func TestWorkspaceVersionsLanguageRestoreRetentionAndDelete(t *testing.T) {
	t.Parallel()
	s, _, mei, _, _ := newPeopleSite(t)

	nbPath := "/Users/mei@example.com/versioned"
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "# Databricks notebook source\nv = 1\n", false))
	nbID := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("object_id"))

	// Saving identical content and language does NOT create a new version.
	same := mei.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nv = 1\n")))
	equal(t, "same version", number(same.at("version")), "1")
	equal(t, "changed=false", same.at("changed"), false)

	// Language belongs to each version: saving SQL creates v2 with language=SQL;
	// stale baseVersion returns 409 and overwrites nothing.
	v2 := mei.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"language":"SQL","content":%q}`, b64("-- Databricks notebook source\nSELECT 2\n")))
	equal(t, "v2", number(v2.at("version")), "2")
	equal(t, "changed=true", v2.at("changed"), true)
	equal(t, "current language is SQL", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("language"), "SQL")
	mei.want(409, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nv = stale\n")))

	// Restore requires baseVersion (400 if missing/0, 409 if stale).
	mei.want(400, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{}`)
	mei.want(409, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{"baseVersion":1}`)

	// Restoring v1 creates v3 with v1's content AND v1's PYTHON language, so v2 (SQL) is not lost.
	v3 := mei.want(200, "POST", wsNative+"objects/"+nbID+"/versions/1/restore", `{"baseVersion":2}`)
	equal(t, "restored creates v3", number(v3.at("version")), "3")
	equal(t, "restored language is PYTHON", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("language"), "PYTHON")
	equal(t, "v3 content equals v1", mustUnb64(t, mei.want(200, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "").at("content")), "# Databricks notebook source\nv = 1\n")

	// Saving with format=AUTO and omitted language infers language from SOURCE header
	// or Jupyter metadata without conflicting with the previous version's language.
	v4 := mei.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":3,"format":"AUTO","content":%q}`, b64("-- Databricks notebook source\nSELECT 4\n")))
	equal(t, "AUTO save SQL header -> v4", number(v4.at("version")), "4")
	equal(t, "v4 language inferred SQL", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("language"), "SQL")
	scalaJup := `{"nbformat":4,"nbformat_minor":5,"metadata":{"language_info":{"name":"scala"}},"cells":[{"id":"c1","cell_type":"code","metadata":{},"source":["val x = 5"],"outputs":[],"execution_count":null}]}`
	v5 := mei.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":4,"format":"AUTO","content":%q}`, b64(scalaJup)))
	equal(t, "AUTO save Jupyter scala -> v5", number(v5.at("version")), "5")
	equal(t, "v5 language inferred SCALA", mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("language"), "SCALA")

	vers := mei.want(200, "GET", wsNative+"objects/"+nbID+"/versions", "")
	strict[api.WorkspaceVersionList](vers)
	equal(t, "5 versions listed", len(vers.at("versions").([]any)), 5)
	v2Content := mei.want(200, "GET", wsNative+"objects/"+nbID+"/versions/2", "")
	strict[api.WorkspaceVersionContent](v2Content)
	equal(t, "v2 language preserved", v2Content.at("language"), "SQL")
	equal(t, "v2 content preserved", mustUnb64(t, v2Content.at("content")), "-- Databricks notebook source\nSELECT 2\n")

	// Retention: versions older than 30 days beyond the last 100 are pruned and their orphaned blobs GC'd.
	for i := 6; i <= 105; i++ {
		body := fmt.Sprintf(`{"nbformat":4,"nbformat_minor":5,"metadata":{"language_info":{"name":"python"}},"cells":[{"id":"c1","cell_type":"code","metadata":{},"source":["old=%d"],"outputs":[],"execution_count":null}]}`, i)
		s.exec(`INSERT INTO workspace_contents (content_hash, content, size_bytes) VALUES (sha256($1::bytea), $1::bytea, octet_length($1::bytea)) ON CONFLICT DO NOTHING`, body)
		s.exec(`INSERT INTO workspace_versions (object_id, version, language, content_hash, saved_by, saved_at) VALUES ($1, $2, 'PYTHON', sha256($3::bytea), $4, now() - interval '45 days')`, nbID, i, body, s.mei)
	}
	s.exec(`UPDATE workspace_objects SET current_version = 105 WHERE object_id = $1`, nbID)
	s.exec(`UPDATE workspace_versions SET saved_at = now() - interval '45 days' WHERE object_id = $1`, nbID)

	mei.want(200, "PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":105,"language":"PYTHON","content":%q}`, b64("# Databricks notebook source\nv = 106\n")))
	if n := s.count("SELECT count(*) FROM workspace_versions WHERE object_id = " + nbID); n != 100 {
		t.Errorf("versions after retention pruning = %d, want 100", n)
	}
	// Verify pruned version content blobs were actually freed from workspace_contents,
	// while retained versions still have their blobs.
	if n := s.count(`SELECT count(*) FROM workspace_contents WHERE encode(content, 'escape') LIKE '%old=6"%'`); n != 0 {
		t.Errorf("pruned version 6 content blob leaked in workspace_contents (%d rows)", n)
	}
	if n := s.count(`SELECT count(*) FROM workspace_contents WHERE encode(content, 'escape') LIKE '%old=7"%'`); n != 1 {
		t.Errorf("retained version 7 content blob missing from workspace_contents (%d rows)", n)
	}

	// Non-empty folder delete requires recursive=true and cleans up all versions & orphaned contents.
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/deltree/child"}`)
	mei.want(200, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/deltree/child/nb", "SOURCE", "PYTHON", "# Databricks notebook source\nunique_blob_gc_12345 = True\n", false))
	delErr := mei.want(400, "POST", wsCompat+"delete", `{"path":"/Users/mei@example.com/deltree","recursive":false}`)
	equal(t, "non-empty error_code", delErr.at("error_code"), "DIRECTORY_NOT_EMPTY")
	mei.want(200, "POST", wsCompat+"delete", `{"path":"/Users/mei@example.com/deltree","recursive":true}`)
	mei.want(404, "GET", wsCompat+"get-status?path=/Users/mei@example.com/deltree/child/nb", "")
	if n := s.count("SELECT count(*) FROM workspace_contents WHERE encode(content, 'escape') LIKE '%unique_blob_gc_12345%'"); n != 0 {
		t.Errorf("orphaned content blob still in workspace_contents (%d rows)", n)
	}
}

func TestWorkspaceConcurrentSavesMoveAndSelfMove(t *testing.T) {
	t.Parallel()
	_, ada, mei, _, _ := newPeopleSite(t)

	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/parent/child"}`)
	mei.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/dest"}`)
	parentID := number(mei.want(200, "GET", wsCompat+"get-status?path=/Users/mei@example.com/parent", "").at("object_id"))

	// Folder moved into itself or its descendant -> 400.
	mei.want(400, "POST", wsNative+"objects/"+parentID+"/move", `{"destinationPath":"/Users/mei@example.com/parent/self"}`)
	mei.want(400, "POST", wsNative+"objects/"+parentID+"/move", `{"destinationPath":"/Users/mei@example.com/parent/child/self"}`)

	// Admin cannot move a folder to /Workspace directly in /.
	ada.want(400, "POST", wsNative+"objects/"+parentID+"/move", `{"destinationPath":"/Workspace/Workspace"}`)

	nbPath := "/Users/mei@example.com/parent/race_nb"
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "# Databricks notebook source\nstart = 0\n", false))
	nbID := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("object_id"))

	// Two saves at the same time from baseVersion=1: exactly one gets 200, the other gets 409!
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64(fmt.Sprintf("# Databricks notebook source\nwinner = %d\n", idx)))
			st, err := mei.send("PUT", wsNative+"objects/"+nbID+"/content", body)
			if err != nil {
				t.Errorf("save %d: %v", idx, err)
				return
			}
			codes[idx] = st
		}(i)
	}
	wg.Wait()
	okCount, conflictCount := 0, 0
	for _, c := range codes {
		if c == 200 {
			okCount++
		} else if c == 409 {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Errorf("concurrent saves statuses = %v, want one 200 and one 409", codes)
	}

	// Move while someone saves concurrently: both succeed (zero deadlocks, valid final state).
	var wg2 sync.WaitGroup
	var saveCode, moveCode int
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		st, err := mei.send("PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":2,"content":%q}`, b64("# Databricks notebook source\nafter_move = 1\n")))
		if err != nil {
			t.Errorf("concurrent save: %v", err)
			return
		}
		saveCode = st
	}()
	go func() {
		defer wg2.Done()
		st, err := mei.send("POST", wsNative+"objects/"+nbID+"/move", `{"destinationPath":"/Users/mei@example.com/dest/renamed_nb"}`)
		if err != nil {
			t.Errorf("concurrent move: %v", err)
			return
		}
		moveCode = st
	}()
	wg2.Wait()
	if saveCode != 200 || moveCode != 200 {
		t.Errorf("concurrent move+save: save=%d move=%d, want 200 & 200", saveCode, moveCode)
	}
	moved := mei.want(200, "GET", wsCompat+"get-status?path=/Users/mei@example.com/dest/renamed_nb", "")
	equal(t, "moved id unchanged", number(moved.at("object_id")), nbID)
	mei.want(404, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "")
	// Verify the saved content itself landed at the moved path (not only 200 status).
	gotMoved := mustUnb64(t, mei.want(200, "GET", wsCompat+"export?path=/Users/mei@example.com/dest/renamed_nb", "").at("content"))
	equal(t, "saved content preserved across concurrent move", gotMoved, "# Databricks notebook source\nafter_move = 1\n")

	// Admin can move a folder directly under '/' (objects.parent_id becomes NULL cleanly).
	ada.want(200, "POST", wsCompat+"mkdirs", `{"path":"/Users/mei@example.com/promote_me"}`)
	promoteID := number(ada.want(200, "GET", wsCompat+"get-status?path=/Users/mei@example.com/promote_me", "").at("object_id"))
	ada.want(200, "POST", wsNative+"objects/"+promoteID+"/move", `{"destinationPath":"/PromotedTop"}`)
	equal(t, "promoted path", ada.want(200, "GET", wsCompat+"get-status?path=/PromotedTop", "").at("path"), "/PromotedTop")
}

// TestWorkspaceLosingARightWhileAChangeWaits proves that permission checks happen
// AFTER locking the row in objects inside the transaction (mirroring
// TestLosingARightWhileAChangeWaits in clusters_test.go).
func TestWorkspaceLosingARightWhileAChangeWaits(t *testing.T) {
	t.Parallel()
	s, _, mei, noam, _ := newPeopleSite(t)

	nbPath := "/Users/mei@example.com/locked_nb"
	mei.want(200, "POST", wsCompat+"import", importJSON(nbPath, "SOURCE", "PYTHON", "# Databricks notebook source\noriginal = 1\n", false))
	nbID := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(nbPath), "").at("object_id"))
	mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+nbID, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)

	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	// Simulate permissions service revoking Noam's grant while holding FOR UPDATE lock on objects.
	if _, err := tx.Exec(t.Context(), "SELECT FROM objects WHERE kind = 'notebooks' AND id = $1 FOR UPDATE", nbID); err != nil {
		t.Fatal(err)
	}
	noamID := s.one("SELECT user_id::text FROM users WHERE email = 'noam@example.com'")
	if _, err := tx.Exec(t.Context(), "DELETE FROM object_grants WHERE kind = 'notebooks' AND id = $1 AND user_id = $2", nbID, noamID); err != nil {
		t.Fatal(err)
	}

	answered := make(chan int, 1)
	go func() {
		status, _ := noam.send("PUT", wsNative+"objects/"+nbID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nstolen = 1\n")))
		answered <- status
	}()

	for waits := false; !waits && len(answered) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := <-answered; status != 404 {
		t.Errorf("save after losing right gave %d, want 404", status)
	}
	// Original version 1 must remain untouched.
	got := mustUnb64(t, mei.want(200, "GET", wsCompat+"export?path="+url.QueryEscape(nbPath), "").at("content"))
	equal(t, "content untouched", got, "# Databricks notebook source\noriginal = 1\n")

	// Also test revoking an INHERITED grant on an ancestor folder while a child save waits!
	folderPath := "/Users/mei@example.com/ancestor_lock"
	childPath := folderPath + "/sub/child_nb"
	mei.want(200, "POST", wsCompat+"mkdirs", fmt.Sprintf(`{"path":%q}`, folderPath+"/sub"))
	mei.want(200, "POST", wsCompat+"import", importJSON(childPath, "SOURCE", "PYTHON", "# Databricks notebook source\nkeep = 1\n", false))
	folderID := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(folderPath), "").at("object_id"))
	childID := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(childPath), "").at("object_id"))
	mei.want(200, "PATCH", "/api/2.0/permissions/directories/"+folderID, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)

	tx2, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(context.Background()) }()
	// Simulate A1 changing permissions on the ancestor folder (takes exclusive workspace lock first).
	if err := access.LockWorkspace(t.Context(), tx2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(t.Context(), "SELECT FROM objects WHERE kind = 'directories' AND id = $1 FOR UPDATE", folderID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(t.Context(), "DELETE FROM object_grants WHERE kind = 'directories' AND id = $1 AND user_id = $2", folderID, noamID); err != nil {
		t.Fatal(err)
	}

	answered2 := make(chan int, 1)
	go func() {
		status, _ := noam.send("PUT", wsNative+"objects/"+childID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nstolen_via_ancestor = 1\n")))
		answered2 <- status
	}()
	for waits := false; !waits && len(answered2) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx2.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := <-answered2; status != 404 {
		t.Errorf("child save after losing ancestor folder grant gave %d, want 404", status)
	}
	// Now prove A1's REAL permissions endpoint takes the workspace lock:
	// hold FOR UPDATE on the ancestor folder row, launch a REAL PUT on A1's
	// permissions endpoint (which acquires LockWorkspace(exclusive) then waits
	// on the folder row), then launch Noam's save on the child notebook.
	// If A1 stopped taking LockWorkspace, Noam's save would slip through with 200!
	mei.want(200, "PATCH", "/api/2.0/permissions/directories/"+folderID, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	tx3, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx3.Rollback(context.Background()) }()
	if _, err := tx3.Exec(t.Context(), "SELECT FROM objects WHERE kind = 'directories' AND id = $1 FOR UPDATE", folderID); err != nil {
		t.Fatal(err)
	}

	a1Done := make(chan int, 1)
	go func() {
		// Real A1 PUT revoking Noam from folderPath while keeping Mei's CAN_MANAGE.
		st, _ := mei.send("PUT", "/api/2.0/permissions/directories/"+folderID, `{"access_control_list":[{"user_name":"mei@example.com","permission_level":"CAN_MANAGE"}]}`)
		a1Done <- st
	}()
	// Wait for A1's real request to acquire LockWorkspace(exclusive) and block on the folder row.
	for waiters := 0; waiters < 1 && len(a1Done) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&waiters); err != nil {
			t.Fatal(err)
		}
	}
	saveDone := make(chan int, 1)
	go func() {
		st, _ := noam.send("PUT", wsNative+"objects/"+childID+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nslipped_past_a1 = 1\n")))
		saveDone <- st
	}()
	// Wait for Noam's save to block on the workspace advisory lock held by A1.
	for waiters := 0; waiters < 2 && len(saveDone) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(&waiters); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx3.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := <-a1Done; st != 200 {
		t.Fatalf("real A1 revoke returned %d, want 200", st)
	}
	if st := <-saveDone; st != 404 {
		t.Errorf("child save racing real A1 revoke returned %d, want 404", st)
	}
	gotChild2 := mustUnb64(t, mei.want(200, "GET", wsCompat+"export?path="+url.QueryEscape(childPath), "").at("content"))
	equal(t, "child content untouched after real A1 revocation", gotChild2, "# Databricks notebook source\nkeep = 1\n")

	// Also prove administrator rights in '/' are re-read AFTER waiting on the workspace lock!
	s.exec("UPDATE users SET administrator = true WHERE user_id = $1", s.mei)
	tx4, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx4.Rollback(context.Background()) }()
	if err := access.LockWorkspace(t.Context(), tx4, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tx4.Exec(t.Context(), "UPDATE users SET administrator = false WHERE user_id = $1", s.mei); err != nil {
		t.Fatal(err)
	}
	rootDone := make(chan int, 1)
	go func() {
		st, _ := mei.send("POST", wsCompat+"mkdirs", `{"path":"/DemotedWhileWaiting"}`)
		rootDone <- st
	}()
	for waits := false; !waits && len(rootDone) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx4.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := <-rootDone; st != 403 {
		t.Errorf("mkdirs in '/' after losing admin while waiting gave %d, want 403", st)
	}
}

// A reader waits between finding a notebook and checking rights. Meanwhile it is cleaned up and shared.
func TestWorkspaceReadsOneMoment(t *testing.T) {
	t.Parallel()
	s, _, mei, noam, _ := newPeopleSite(t)
	path := "/Users/mei@example.com/moment"
	mei.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\nsecret = 1\n", false))
	id := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(path), "").at("object_id"))
	mei.want(200, "PUT", wsNative+"objects/"+id+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nclean = 1\n")))
	s.exec("UPDATE workspace_objects SET current_version = 1 WHERE object_id = $1", id) // the clean version isn't there yet
	noam.want(404, "GET", wsCompat+"export?path="+url.QueryEscape(path), "")            // makes the home folder too

	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	for _, q := range []string{
		"LOCK TABLE object_grants IN ACCESS EXCLUSIVE MODE",
		"UPDATE workspace_objects SET current_version = 2 WHERE object_id = " + id,
		"INSERT INTO object_grants (kind, id, level, user_id) SELECT 'notebooks', '" + id + "', 'CAN_READ', user_id FROM users WHERE email = 'noam@example.com'",
	} {
		if _, err := tx.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	answered := make(chan int, 1)
	go func() {
		status, _ := noam.send("GET", wsCompat+"export?path="+url.QueryEscape(path), "")
		answered <- status
	}()
	for waits := false; !waits && len(answered) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND relation = 'object_grants'::regclass)").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := <-answered; status != 404 {
		t.Errorf("a reader without rights at that moment got %d, want 404", status)
	}
	noam.want(200, "GET", wsCompat+"export?path="+url.QueryEscape(path), "")
}

// TestWorkspaceReadSnapshotConsistency verifies that version reads cannot read
// a newly saved version after CAN_EDIT is revoked.
func TestWorkspaceReadSnapshotConsistency(t *testing.T) {
	t.Parallel()
	_, _, mei, noam, _ := newPeopleSite(t)

	// Version read after losing CAN_EDIT: Mei shares a notebook at CAN_EDIT,
	// then revokes Noam's CAN_EDIT (downgrades to CAN_READ) and saves v2 with
	// POST_REVOKE_SECRET, while Noam races GET /versions/2 and GET /versions.
	// Noam must NEVER read v2 (only 404 before v2 exists or 403 after downgrade).
	for i := range 12 {
		p := fmt.Sprintf("/Users/mei@example.com/snap_ver_%d", i)
		mei.want(200, "POST", wsCompat+"import", importJSON(p, "SOURCE", "PYTHON", "# Databricks notebook source\nV1 = True\n", false))
		id := number(mei.want(200, "GET", wsCompat+"get-status?path="+url.QueryEscape(p), "").at("object_id"))
		mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)

		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					st, err := noam.send("GET", wsNative+"objects/"+id+"/versions/2", "")
					if err != nil {
						return
					}
					if st == 200 {
						t.Errorf("read version 2 after losing CAN_EDIT on iteration %d", i)
					} else if st != 404 && st != 403 {
						t.Errorf("unexpected getVersion status %d on iteration %d", st, i)
					}
				}
			}
		}()

		mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_READ"}]}`)
		mei.want(200, "PUT", wsNative+"objects/"+id+"/content", fmt.Sprintf(`{"baseVersion":1,"content":%q}`, b64("# Databricks notebook source\nPOST_REVOKE_SECRET = True\n")))
		close(stop)
		wg.Wait()
		noam.want(403, "GET", wsNative+"objects/"+id+"/versions", "")
		noam.want(403, "GET", wsNative+"objects/"+id+"/versions/2", "")
	}
}

func TestWorkspaceFiles(t *testing.T) {
	t.Parallel()
	s, _, mei, noam, user := newPeopleSite(t)
	person, err := strconv.ParseInt(user, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/Users/mei@example.com/task.py"
	const raw = "\ufeff# Databricks notebook source\r\nprint('π')\r\n"
	mei.want(200, "POST", wsCompat+"import", importJSON(path, "RAW", "", raw, false))
	info := mei.want(200, "GET", wsCompat+"get-status?path="+path, "")
	id := number(info.at("object_id"))
	equal(t, "type", info.at("object_type"), "FILE")
	equal(t, "size", number(info.at("size")), strconv.Itoa(len(raw)))
	export := wsCompat + "export?path=" + path + "&format="
	noam.want(404, "GET", export+"RAW", "")
	if _, err := workspace.Source(t.Context(), s.db, person, path); err == nil {
		t.Fatal("stranger got source")
	}
	perm := "/api/2.0/permissions/files/" + id
	mei.want(200, "GET", perm+"/permissionLevels", "")
	mei.want(200, "PATCH", perm, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_READ"}]}`)
	for _, format := range []string{"AUTO", "SOURCE", "RAW"} {
		equal(t, format, mustUnb64(t, noam.want(200, "GET", export+format, "").at("content")), raw)
	}
	listed := noam.want(200, "GET", wsCompat+"list?path="+path, "")
	equal(t, "listed kind", listed.texts(listed.at("objects"), "object_type"), "FILE")
	noam.want(400, "GET", export+"JUPYTER", "")
	if _, err := workspace.Source(t.Context(), s.db, person, path); err == nil {
		t.Fatal("reader got runnable source")
	}
	change := importJSON(path, "AUTO", "", "print(2)\r\n", true)
	noam.want(403, "POST", wsCompat+"import", change)
	mei.want(200, "PATCH", perm, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	noam.want(200, "POST", wsCompat+"import", change)
	src, err := workspace.Source(t.Context(), s.db, person, path)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "id", strconv.FormatInt(src.ID, 10), id)
	equal(t, "kind", src.Kind, "files")
	equal(t, "language", src.Language, "")
	equal(t, "version", src.Version, 2)
	equal(t, "editor", src.SavedBy, person)
	equal(t, "bytes", string(src.Content), "print(2)\r\n")
	mei.want(400, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "x=1", true))
	nb := path + ".sql"
	mei.want(200, "POST", wsCompat+"import", importJSON(nb, "AUTO", "", "-- Databricks notebook source\nselect 1", false))
	mei.want(400, "POST", wsCompat+"import", importJSON(nb, "RAW", "", "select 2", true))
	home := mei.want(200, "GET", wsCompat+"get-status?path=/Users/mei@example.com", "")
	mei.want(200, "PATCH", "/api/2.0/permissions/directories/"+number(home.at("object_id")), `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_RUN"}]}`)
	notebook, err := workspace.Source(t.Context(), s.db, person, nb)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "notebook language", notebook.Language, "SQL")
	equal(t, "stored notebook", string(notebook.Content), mustUnb64(t, noam.want(200, "GET", wsCompat+"export?format=JUPYTER&path="+nb, "").at("content")))
	obj := wsNative + "objects/" + id
	mei.want(404, "GET", obj+"/versions", "")
	mei.want(404, "GET", obj+"/versions/1", "")
	mei.want(404, "POST", obj+"/versions/1/restore", `{"baseVersion":2}`)
	mei.want(404, "PUT", obj+"/content", `{"baseVersion":2,"content":""}`)
	runs := "/datawell/1/notebooks/" + id + "/runs"
	mei.want(404, "GET", runs, "")
	mei.want(404, "POST", runs, `{"cluster_id":"test","cells":[{"cell":"a","language":"SQL","text":"select 1"}]}`)
	mei.want(400, "POST", obj+"/move", `{"destinationPath":"/Users/mei@example.com/bad.exe"}`)
	mei.want(200, "POST", wsCompat+"delete", fmt.Sprintf(`{"path":%q}`, path))
}
