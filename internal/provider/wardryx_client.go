package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// WardryxClient is a minimal HTTP client for Wardryx's admin policy-as-code
// API (internal/api in the wardryx repo). It carries the operator's own
// admin-role bearer key and talks to the /v1/policies routes the
// taipan_policy resource needs. Matched byte-for-byte against wardryx's
// internal/api/api.go handlePutPolicy/handleGetPolicy/handleDeletePolicy.
type WardryxClient struct {
	// BaseURL has no trailing slash, e.g. https://wardryx.acme.example.
	BaseURL string
	// APIKey is sent verbatim as "Authorization: Bearer <APIKey>". This is
	// just the key segment of one WARDRYX_KEYS entry (key:org:role) --
	// wardryx's ParseKeys maps the wire token to its Principal by that
	// segment alone (internal/api/auth.go), so the org and role are never
	// part of what goes over the wire. Every /v1/policies route requires
	// the key's role to be admin (Server.requireAdmin), enforced
	// server-side, not by this client.
	APIKey     string
	HTTPClient *http.Client

	// writes makes PUT and DELETE take turns. One apply writes many
	// resources at once, and Wardryx before 2.10.1 does not order policy
	// writes itself, so two could be answered 200 with one in force.
	writes sync.Mutex
}

// WardryxPolicyDocument is one policy body, sent as the PUT /v1/policies/{id}
// request and decoded from its (and GET's) response. PUT replaces the whole
// stored policy, so a field wardryx has and this type does not is a field a
// write removes: testdata/wardryx-policy-fields.txt pins wardryx's list and
// TestWardryxPolicySchemaMatchesThePinnedFields holds the schema to it.
//
// The two thresholds are pointers because wardryx's are: absent means "no
// threshold" and zero means "every priced call". Every other field's zero
// value means "no constraint of that kind" in wardryx, the same as absent, so
// omitempty loses nothing there.
type WardryxPolicyDocument struct {
	Name                  string             `json:"name,omitempty"`
	Target                string             `json:"target"`
	Org                   string             `json:"org,omitempty"`
	DenyTool              []string           `json:"deny_tool,omitempty"`
	AllowTool             []string           `json:"allow_tool,omitempty"`
	AllowModels           []string           `json:"allow_models,omitempty"`
	AllowDomains          []string           `json:"allow_domains,omitempty"`
	RequireHumanAboveUSD  *float64           `json:"require_human_above_usd,omitempty"`
	DenyAboveUSD          *float64           `json:"deny_above_usd,omitempty"`
	MaxSteps              int64              `json:"max_steps,omitempty"`
	DenyIfUnattested      bool               `json:"deny_if_unattested,omitempty"`
	RequireIdentitySource []string           `json:"require_identity_source,omitempty"`
	DenyIfChainUnproven   bool               `json:"deny_if_chain_unproven,omitempty"`
	MaxChainDepth         int64              `json:"max_chain_depth,omitempty"`
	RequireRootPrincipal  string             `json:"require_root_principal,omitempty"`
	HoldIfSignal          *WardryxSignalRule `json:"hold_if_signal,omitempty"`
	GrantTool             []string           `json:"grant_tool,omitempty"`
}

// WardryxSignalRule is hold_if_signal. A threshold of zero is sent, and
// when_absent is a pointer so that a written "" reaches wardryx, which refuses
// it, instead of turning into the default on the way.
type WardryxSignalRule struct {
	Name           string   `json:"name"`
	Values         []string `json:"values"`
	MinProbability *float64 `json:"min_probability"`
	WhenAbsent     *string  `json:"when_absent,omitempty"`
}

// WardryxPolicyRecord is PUT/GET /v1/policies/{id}'s response shape:
// WardryxPolicyDocument's fields (embedded, so its JSON tags flatten onto
// this one) plus the id and last-write timestamp wardryx's policyDTO adds
// on top. Mirrors wardryx's internal/api.policyDTO.
type WardryxPolicyRecord struct {
	ID string `json:"id"`
	WardryxPolicyDocument
	UpdatedAt string `json:"updated_at,omitempty"`

	// Stored is every field the response held, as decoded JSON, and Unknown
	// names those this provider has no attribute for; a nested one reads
	// "hold_if_signal.x".
	Stored  map[string]any `json:"-"`
	Unknown []string       `json:"-"`
}

// jsonFieldNames is the set of names t's fields carry on the wire.
func jsonFieldNames(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous {
			for name := range jsonFieldNames(f.Type) {
				out[name] = true
			}
			continue
		}
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "-" {
			out[name] = true
		}
	}
	return out
}

// decodePolicyRecord decodes a policy response and notes which fields it held,
// so a field a newer wardryx added is named instead of dropped.
func decodePolicyRecord(body []byte) (*WardryxPolicyRecord, error) {
	var rec WardryxPolicyRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &rec.Stored); err != nil {
		return nil, err
	}
	known := jsonFieldNames(reflect.TypeOf(rec))
	for name := range rec.Stored {
		if !known[name] {
			rec.Unknown = append(rec.Unknown, name)
		}
	}
	// The typed decode above has already refused a hold_if_signal that is not
	// an object.
	hold, _ := rec.Stored["hold_if_signal"].(map[string]any)
	known = jsonFieldNames(reflect.TypeOf(WardryxSignalRule{}))
	for name := range hold {
		if !known[name] {
			rec.Unknown = append(rec.Unknown, "hold_if_signal."+name)
		}
	}
	slices.Sort(rec.Unknown)
	return &rec, nil
}

// PutPolicy creates or replaces the policy stored under id via
// PUT /v1/policies/{id}. Upsert semantics: a second PutPolicy under the
// same id replaces the first, matching wardryx's handlePutPolicy.
func (c *WardryxClient) PutPolicy(ctx context.Context, id string, doc WardryxPolicyDocument) (*WardryxPolicyRecord, error) {
	reqBody, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode policy document: %w", err)
	}

	url := fmt.Sprintf("%s/v1/policies/%s", c.BaseURL, id)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("build put policy request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	c.writes.Lock()
	defer c.writes.Unlock()
	respBody, status, err := c.do(httpReq)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &APIError{StatusCode: status, Body: string(respBody)}
	}

	result, err := decodePolicyRecord(respBody)
	if err != nil {
		return nil, fmt.Errorf("decode put policy response: %w", err)
	}
	return result, nil
}

// GetPolicy reads the policy stored under id via GET /v1/policies/{id}.
// Returns an *APIError with StatusCode 404 (wrapped, use errors.As) when no
// such policy exists -- callers implementing Terraform's Read semantics
// check for that specifically to drop the resource from state.
func (c *WardryxClient) GetPolicy(ctx context.Context, id string) (*WardryxPolicyRecord, error) {
	url := fmt.Sprintf("%s/v1/policies/%s", c.BaseURL, id)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build get policy request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	respBody, status, err := c.do(httpReq)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &APIError{StatusCode: status, Body: string(respBody)}
	}

	result, err := decodePolicyRecord(respBody)
	if err != nil {
		return nil, fmt.Errorf("decode get policy response: %w", err)
	}
	return result, nil
}

// DeletePolicy removes the policy stored under id via DELETE
// /v1/policies/{id}. Unlike TokenFuse Cloud's budget endpoint (no
// server-side delete, see CloudClient), wardryx's policy API has a real
// DELETE, so this performs one -- destroying a taipan_policy resource
// actually removes the rule from wardryx, not just from Terraform state.
func (c *WardryxClient) DeletePolicy(ctx context.Context, id string) error {
	url := fmt.Sprintf("%s/v1/policies/%s", c.BaseURL, id)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("build delete policy request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)

	c.writes.Lock()
	defer c.writes.Unlock()
	respBody, status, err := c.do(httpReq)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &APIError{StatusCode: status, Body: string(respBody)}
	}
	return nil
}

// do executes an HTTP request and returns the fully-drained response body
// and status code. Centralized so PutPolicy/GetPolicy/DeletePolicy share the
// same transport error wrapping and body-close handling, mirroring
// CloudClient.do, including the maxResponseBytes cap defined there (this
// client and CloudClient share the package, so the constant is not
// redeclared): a wardryx response over the cap is refused, not truncated,
// for the same reason CloudClient.do gives.
func (c *WardryxClient) do(httpReq *http.Request) ([]byte, int, error) {
	httpResp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, 0, fmt.Errorf("call wardryx API: %w", err)
	}
	defer httpResp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, 0, fmt.Errorf("read wardryx API response: %w", err)
	}
	if len(respBody) > maxResponseBytes {
		return nil, 0, fmt.Errorf("wardryx API response exceeded the %d byte cap, refusing rather than truncating", maxResponseBytes)
	}
	return respBody, httpResp.StatusCode, nil
}
