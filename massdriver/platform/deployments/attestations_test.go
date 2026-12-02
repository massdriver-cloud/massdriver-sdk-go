package deployments_test

import (
	"errors"
	"testing"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/gqltest"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/deployments"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

func TestIterAttestations(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"deployment": map[string]any{
				"id": "dep-1",
				"alphaAttestations": map[string]any{
					"cursor": map[string]any{},
					"items": []map[string]any{
						{
							"digest":        "sha256:aa",
							"kind":          "COMPLIANCE",
							"step":          "src",
							"predicateType": "https://massdriver.cloud/attestations/compliance/v1",
							"statement":     map[string]any{"_type": "https://in-toto.io/Statement/v1"},
							"createdAt":     "2026-12-01T10:00:00Z",
							"signature":     map[string]any{"verified": false},
							"provenance":    nil,
							"compliance": map[string]any{
								"tool": "checkov", "passed": 41, "failed": 2, "skipped": 3,
								"findings": map[string]any{
									"cursor": map[string]any{"next": "f2"},
									"items": []map[string]any{
										{"ruleId": "CKV_AWS_157", "level": "error", "file": "src/main.tf", "line": 42, "message": "RDS instance is not multi-AZ", "planValue": "false"},
									},
								},
							},
						},
						{
							"digest":        "sha256:bb",
							"kind":          "PROVENANCE",
							"predicateType": "https://slsa.dev/provenance/v1",
							"statement":     map[string]any{},
							"createdAt":     "2026-12-01T10:00:00Z",
							"signature":     map[string]any{"verified": false},
							"provenance": map[string]any{
								"bundle": map[string]any{"repo": "aws-rds", "version": "1.4.0", "digest": "sha256:cc"},
								"inputs": []map[string]any{{"name": "params.json", "digest": "sha256:dd"}},
							},
							"compliance": nil,
						},
					},
				},
			},
		}),
	)

	got, err := types.Collect(newService(gqlClient).IterAttestations(t.Context(), "dep-1", deployments.ListAttestationsInput{
		Kinds:            []string{types.AttestationKindCompliance, types.AttestationKindProvenance},
		Step:             "src",
		FindingsPageSize: 5,
	}))
	if err != nil {
		t.Fatalf("IterAttestations: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d attestations, want 2", len(got))
	}

	c := got[0]
	if c.Kind != types.AttestationKindCompliance || c.Step != "src" || c.Provenance != nil || c.Compliance == nil {
		t.Fatalf("compliance attestation = %+v", c)
	}
	if c.Statement["_type"] != "https://in-toto.io/Statement/v1" {
		t.Errorf("Statement = %v", c.Statement)
	}
	if c.Compliance.Failed != 2 || c.Compliance.FindingsNext != "f2" || len(c.Compliance.Findings) != 1 {
		t.Errorf("Compliance = %+v", c.Compliance)
	}
	if f := c.Compliance.Findings[0]; f.RuleID != "CKV_AWS_157" || f.Line != 42 || f.PlanValue != "false" {
		t.Errorf("Finding = %+v", f)
	}

	p := got[1]
	if p.Compliance != nil || p.Provenance == nil || p.Provenance.Bundle == nil || p.Provenance.Bundle.Repo != "aws-rds" {
		t.Fatalf("provenance attestation = %+v", p)
	}
	if len(p.Provenance.Inputs) != 1 || p.Provenance.Inputs[0].Name != "params.json" {
		t.Errorf("Inputs = %+v", p.Provenance.Inputs)
	}

	vars := gqlClient.Requests()[0].Variables
	if vars["id"] != "dep-1" {
		t.Errorf("id = %v, want dep-1", vars["id"])
	}
	filter, _ := vars["filter"].(map[string]any)
	kind, _ := filter["kind"].(map[string]any)
	if in, _ := kind["in"].([]any); len(in) != 2 || in[0] != "COMPLIANCE" {
		t.Errorf("filter.kind.in = %v", kind["in"])
	}
	step, _ := filter["step"].(map[string]any)
	if step["eq"] != "src" {
		t.Errorf("filter.step.eq = %v, want src", step["eq"])
	}
	findings, _ := vars["findingsCursor"].(map[string]any)
	if findings["limit"] != float64(5) {
		t.Errorf("findingsCursor = %v, want limit 5", vars["findingsCursor"])
	}
}

func TestIterAttestations_NoFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"deployment": map[string]any{
				"id":                "dep-1",
				"alphaAttestations": map[string]any{"cursor": map[string]any{}, "items": []map[string]any{}},
			},
		}),
	)

	got, err := types.Collect(newService(gqlClient).IterAttestations(t.Context(), "dep-1", deployments.ListAttestationsInput{}))
	if err != nil || len(got) != 0 {
		t.Fatalf("got (%v, %v), want no attestations", got, err)
	}
	vars := gqlClient.Requests()[0].Variables
	for _, name := range []string{"filter", "findingsCursor"} {
		if _, ok := vars[name]; ok {
			t.Errorf("variable %s sent, want it left out", name)
		}
	}
}

func TestIterAttestations_NotFound(t *testing.T) {
	gqlClient := gqltest.NewClient(gqltest.RespondWithData(map[string]any{"deployment": nil}))

	_, err := types.Collect(newService(gqlClient).IterAttestations(t.Context(), "missing", deployments.ListAttestationsInput{}))
	if !errors.Is(err, gql.ErrNotFound) {
		t.Fatalf("err = %v, want gql.ErrNotFound", err)
	}
}
