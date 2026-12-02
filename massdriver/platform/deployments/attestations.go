package deployments

import (
	"context"
	"fmt"
	"iter"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/scalars"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/gen"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/paging"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

// Attestation is an in-toto statement about a deployment or one of its
// steps — alias of [types.Attestation].
type Attestation = types.Attestation

// ListAttestationsInput controls a [Service.IterAttestations] /
// [Service.ListAttestationsPage] call. The zero value lists every
// attestation of the deployment, newest first.
type ListAttestationsInput struct {
	// Kinds limits results to these kinds, the types.AttestationKind
	// constants.
	Kinds []string
	// Step limits results to attestations about one step, for example
	// "src". Provenance is about the whole deployment and has no step.
	Step string
	// FindingsPageSize bounds how many findings each compliance attestation
	// carries (1..100). Zero lets the server pick its default.
	FindingsPageSize int
	// PageSize bounds how many attestations each underlying request fetches
	// (1..100). Zero lets the server pick its default.
	PageSize int
	// After is the opaque cursor from a prior [types.Page].Next, selecting
	// which page to start from. Empty starts at the first page.
	After string
}

// IterAttestations returns a lazy [iter.Seq2] over a deployment's
// attestations, newest first, fetching pages on demand. To buffer every
// attestation into a slice, wrap with [types.Collect].
//
// Alpha: the API behind this method can change or be removed at any time.
func (s *Service) IterAttestations(ctx context.Context, deploymentID string, input ListAttestationsInput) iter.Seq2[Attestation, error] {
	return paging.Iter(ctx, input.After, s.attestationsPage(deploymentID, input))
}

// ListAttestationsPage returns a single page of a deployment's
// attestations. input.PageSize bounds the page and input.After (an opaque
// cursor from a prior page's Next) selects which page.
//
// Alpha: the API behind this method can change or be removed at any time.
func (s *Service) ListAttestationsPage(ctx context.Context, deploymentID string, input ListAttestationsInput) (types.Page[Attestation], error) {
	return s.attestationsPage(deploymentID, input)(ctx, input.After)
}

func (s *Service) attestationsPage(deploymentID string, input ListAttestationsInput) paging.FetchFunc[Attestation] {
	filter := buildAttestationsFilter(input)
	var findingsCursor *scalars.Cursor
	if input.FindingsPageSize > 0 {
		findingsCursor = scalars.NewCursor(input.FindingsPageSize, "")
	}
	return func(ctx context.Context, after string) (types.Page[Attestation], error) {
		resp, err := gen.ListDeploymentAttestations(ctx, s.client.GQLv2, s.client.Config.OrganizationID, deploymentID, filter, scalars.NewCursor(input.PageSize, after), findingsCursor)
		if err != nil {
			return types.Page[Attestation]{}, gql.ClassifyError(fmt.Errorf("list attestations for deployment %s: %w", deploymentID, err))
		}
		if resp.Deployment.Id == "" {
			return types.Page[Attestation]{}, fmt.Errorf("list attestations for deployment %s: %w", deploymentID, gql.ErrNotFound)
		}
		page := resp.Deployment.AlphaAttestations
		items := make([]Attestation, 0, len(page.Items))
		for _, item := range page.Items {
			items = append(items, toAttestation(item))
		}
		return types.Page[Attestation]{Items: items, Next: page.Cursor.Next, Previous: page.Cursor.Previous}, nil
	}
}

func buildAttestationsFilter(input ListAttestationsInput) *gen.AlphaAttestationsFilter {
	if len(input.Kinds) == 0 && input.Step == "" {
		return nil
	}
	filter := &gen.AlphaAttestationsFilter{}
	if len(input.Kinds) > 0 {
		kinds := make([]gen.AlphaAttestationKind, len(input.Kinds))
		for i, k := range input.Kinds {
			kinds[i] = gen.AlphaAttestationKind(k)
		}
		filter.Kind = &gen.AlphaAttestationKindFilter{In: kinds}
	}
	if input.Step != "" {
		filter.Step = &gen.StringFilter{Eq: input.Step}
	}
	return filter
}

func toAttestation(v gen.ListDeploymentAttestationsDeploymentAlphaAttestationsAlphaAttestationsPageItemsAlphaAttestation) Attestation {
	a := Attestation{
		Digest:        v.Digest,
		Kind:          string(v.Kind),
		Step:          v.Step,
		PredicateType: v.PredicateType,
		Statement:     v.Statement,
		CreatedAt:     v.CreatedAt,
		Signature:     types.AttestationSignature{Verified: v.Signature.Verified},
	}
	if p := v.Provenance; p != nil {
		a.Provenance = &types.AttestationProvenance{Inputs: make([]types.AttestationArtifact, 0, len(p.Inputs))}
		if b := p.Bundle; b != nil {
			a.Provenance.Bundle = &types.AttestationBundle{Repo: b.Repo, Version: b.Version, Digest: b.Digest}
		}
		for _, in := range p.Inputs {
			a.Provenance.Inputs = append(a.Provenance.Inputs, types.AttestationArtifact{Name: in.Name, Digest: in.Digest})
		}
	}
	if c := v.Compliance; c != nil {
		a.Compliance = &types.AttestationCompliance{
			Tool:         c.Tool,
			Passed:       c.Passed,
			Failed:       c.Failed,
			Skipped:      c.Skipped,
			Findings:     make([]types.AttestationFinding, 0, len(c.Findings.Items)),
			FindingsNext: c.Findings.Cursor.Next,
		}
		for _, f := range c.Findings.Items {
			a.Compliance.Findings = append(a.Compliance.Findings, types.AttestationFinding{
				RuleID:    f.RuleId,
				Level:     f.Level,
				File:      f.File,
				Line:      f.Line,
				Message:   f.Message,
				PlanValue: f.PlanValue,
			})
		}
	}
	return a
}
