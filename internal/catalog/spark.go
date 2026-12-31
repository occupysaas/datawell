package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/occupysaas/datawell/internal/httpapi"
)

// sparkAddress is where an environment finds the catalog. deploy/engines/spark says the same.
const sparkAddress = "http://catalog:8080"

// SparkSettings lets a session in Spark use the catalogs that someone may see, as that
// person. They hold a token, so don't write them anywhere.
func (c *Client) SparkSettings(ctx context.Context, person int64) (map[string]string, error) {
	// A new one, because it has to last for as long as the statement. Nothing else uses it.
	tok, err := c.token(ctx, person, true)
	if err != nil {
		return nil, err
	}
	out, next := map[string]string{}, ""
	for range maxPages {
		q := url.Values{"max_results": {"100"}}
		if next != "" {
			q.Set("page_token", next)
		}
		status, raw, err := c.doRaw(ctx, http.MethodGet, ucPrefix+"/catalogs?"+q.Encode(), tok, nil)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, c.translateError("listCatalogs", status, raw)
		}
		var page struct {
			Catalogs      []ucCatalogSummary `json:"catalogs"`
			NextPageToken string             `json:"next_page_token"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		for _, one := range page.Catalogs {
			// Spark keeps these names for itself. With a dot, one could be a setting of another.
			if name := one.Name; !strings.Contains(name, ".") && name != "spark_catalog" && name != "system" && name != "session" {
				at := "spark.sql.catalog." + name
				out[at], out[at+".uri"], out[at+".token"] = "io.unitycatalog.spark.UCSingleCatalog", sparkAddress, tok
			}
		}
		if page.NextPageToken == "" || page.NextPageToken == next {
			return out, nil
		}
		next = page.NextPageToken
	}
	return nil, &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
}
