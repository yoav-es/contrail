package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// OpenAPI 3.1 schemas are JSON Schema draft 2020-12, so a plain 2020-12
// validator checks response bodies against api/openapi.yaml exactly,
// including `type: [string, "null"]`.

const openapiURL = "https://contrail.invalid/openapi.json"

type contract struct {
	compiler *jsonschema.Compiler
	mu       sync.Mutex
	cache    map[string]*jsonschema.Schema
}

var (
	contractOnce sync.Once
	theContract  *contract
	contractErr  error
)

func loadContract() (*contract, error) {
	contractOnce.Do(func() {
		raw, err := os.ReadFile(filepath.Join(backendRoot, "..", "api", "openapi.yaml"))
		if err != nil {
			contractErr = err
			return
		}
		var doc any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			contractErr = fmt.Errorf("parse openapi.yaml: %w", err)
			return
		}
		// Round-trip through JSON so every value has a JSON type.
		js, err := json.Marshal(doc)
		if err != nil {
			contractErr = fmt.Errorf("openapi.yaml to json: %w", err)
			return
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(js))
		if err != nil {
			contractErr = err
			return
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		if err := c.AddResource(openapiURL, inst); err != nil {
			contractErr = fmt.Errorf("add openapi resource: %w", err)
			return
		}
		theContract = &contract{compiler: c, cache: map[string]*jsonschema.Schema{}}
	})
	return theContract, contractErr
}

// pointerEscape escapes one JSON-pointer token and percent-encodes the
// characters that are not allowed raw in a URL fragment.
func pointerEscape(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	s = strings.ReplaceAll(s, "{", "%7B")
	s = strings.ReplaceAll(s, "}", "%7D")
	return s
}

func (c *contract) schema(pointer string) (*jsonschema.Schema, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.cache[pointer]; ok {
		return s, nil
	}
	s, err := c.compiler.Compile(openapiURL + "#" + pointer)
	if err != nil {
		return nil, err
	}
	c.cache[pointer] = s
	return s, nil
}

// validateResponse checks body against the schema of the GET operation
// pathTemplate (e.g. "/airports/{code}") for the given status code and
// content type, as declared in api/openapi.yaml.
func validateResponse(t *testing.T, pathTemplate string, status int, contentType string, body []byte) {
	t.Helper()
	c, err := loadContract()
	if err != nil {
		t.Fatalf("load api/openapi.yaml: %v", err)
	}
	var pointer string
	if status >= 400 {
		// Every error response uses the shared Problem schema.
		pointer = "/components/schemas/Problem"
	} else {
		pointer = fmt.Sprintf("/paths/%s/get/responses/%d/content/%s/schema",
			pointerEscape(pathTemplate), status, pointerEscape(contentType))
	}
	s, err := c.schema(pointer)
	if err != nil {
		t.Fatalf("openapi.yaml has no schema for GET %s %d (%s): %v", pathTemplate, status, contentType, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("GET %s: response is not valid JSON: %v\n%s", pathTemplate, err, body)
	}
	if err := s.Validate(inst); err != nil {
		t.Errorf("GET %s %d: body does not match api/openapi.yaml:\n%v\nbody: %s", pathTemplate, status, err, body)
	}
}

// TestContractLoads checks the validator itself: every 200 schema in the
// spec compiles, and the schema rejects an obviously wrong body.
func TestContractLoads(t *testing.T) {
	c, err := loadContract()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/healthz", "/readyz", "/countries", "/airports", "/airports/nearby",
		"/airports/{code}", "/airports/{code}/routes", "/airlines",
		"/airlines/{id}", "/airlines/{id}/routes",
	} {
		ptr := fmt.Sprintf("/paths/%s/get/responses/200/content/application~1json/schema", pointerEscape(p))
		if _, err := c.schema(ptr); err != nil {
			t.Errorf("compile schema for %s: %v", p, err)
		}
	}
	s, err := c.schema("/paths/" + pointerEscape("/airports") + "/get/responses/200/content/application~1json/schema")
	if err != nil {
		t.Fatal(err)
	}
	bad, _ := jsonschema.UnmarshalJSON(strings.NewReader(`{"items": null, "next_cursor": null}`))
	if s.Validate(bad) == nil {
		t.Error("validator accepted items: null; it must enforce the schema")
	}
	good, _ := jsonschema.UnmarshalJSON(strings.NewReader(`{"items": [], "next_cursor": null}`))
	if err := s.Validate(good); err != nil {
		t.Errorf("validator rejected an empty page: %v", err)
	}
}
