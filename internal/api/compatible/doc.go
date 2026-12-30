// Package compatible holds the request and response types of the compatible API in
// api/compatible.json. They come from databricks-sdk-go: see NOTICE.
package compatible

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config ../../../api/oapi-codegen.compatible.yaml -o types.gen.go ../../../api/compatible.json
