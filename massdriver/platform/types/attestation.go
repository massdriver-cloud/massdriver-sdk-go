package types

import "time"

// Attestation kinds, as [Attestation].Kind reports them.
const (
	AttestationKindProvenance = "PROVENANCE"
	AttestationKindCompliance = "COMPLIANCE"
	AttestationKindInventory  = "INVENTORY"
)

// Attestation is an in-toto statement about a deployment or one of its
// steps, pushed by the provisioner as an OCI referrer of the deployment.
//
// Alpha: the API behind this type can change or be removed at any time.
type Attestation struct {
	// Digest is the digest of the attestation's OCI manifest.
	Digest string `json:"digest" mapstructure:"digest"`
	// Kind is one of the AttestationKind constants.
	Kind string `json:"kind" mapstructure:"kind"`
	// Step is the bundle step the attestation is about, or "" when it is
	// about the whole deployment.
	Step          string `json:"step,omitempty" mapstructure:"step"`
	PredicateType string `json:"predicateType" mapstructure:"predicateType"`
	// Statement is the full in-toto statement.
	Statement map[string]any       `json:"statement" mapstructure:"statement"`
	CreatedAt time.Time            `json:"createdAt,omitzero" mapstructure:"createdAt"`
	Signature AttestationSignature `json:"signature" mapstructure:"signature"`
	// Provenance is set only when Kind is PROVENANCE.
	Provenance *AttestationProvenance `json:"provenance,omitempty" mapstructure:"provenance"`
	// Compliance is set only when Kind is COMPLIANCE.
	Compliance *AttestationCompliance `json:"compliance,omitempty" mapstructure:"compliance"`
}

// AttestationSignature is the signature on an [Attestation].
type AttestationSignature struct {
	// Verified is true when Massdriver checked the signature.
	Verified bool `json:"verified" mapstructure:"verified"`
}

// AttestationProvenance is what a deployment ran, read from its SLSA
// provenance.
type AttestationProvenance struct {
	// Bundle is nil when the provenance does not record one.
	Bundle *AttestationBundle    `json:"bundle,omitempty" mapstructure:"bundle"`
	Inputs []AttestationArtifact `json:"inputs" mapstructure:"inputs"`
}

// AttestationBundle is the bundle version a deployment ran.
type AttestationBundle struct {
	Repo    string `json:"repo" mapstructure:"repo"`
	Version string `json:"version,omitempty" mapstructure:"version"`
	Digest  string `json:"digest,omitempty" mapstructure:"digest"`
}

// AttestationArtifact is a named input, such as `params.json`, and its
// digest.
type AttestationArtifact struct {
	Name   string `json:"name" mapstructure:"name"`
	Digest string `json:"digest,omitempty" mapstructure:"digest"`
}

// AttestationCompliance is the result of a compliance scan of one step's
// plan.
type AttestationCompliance struct {
	Tool    string `json:"tool,omitempty" mapstructure:"tool"`
	Passed  int    `json:"passed" mapstructure:"passed"`
	Failed  int    `json:"failed" mapstructure:"failed"`
	Skipped int    `json:"skipped" mapstructure:"skipped"`
	// Findings is the first page of the SARIF results, in report order.
	Findings []AttestationFinding `json:"findings" mapstructure:"findings"`
	// FindingsNext is the cursor of the next page of findings, or "" when
	// Findings holds them all. The full report is in the statement.
	FindingsNext string `json:"findingsNext,omitempty" mapstructure:"findingsNext"`
}

// AttestationFinding is one SARIF result of a compliance scan.
type AttestationFinding struct {
	RuleID string `json:"ruleId,omitempty" mapstructure:"ruleId"`
	// Level is the SARIF level: error, warning, note, or none.
	Level   string `json:"level,omitempty" mapstructure:"level"`
	File    string `json:"file,omitempty" mapstructure:"file"`
	Line    int    `json:"line,omitempty" mapstructure:"line"`
	Message string `json:"message,omitempty" mapstructure:"message"`
	// PlanValue is the SARIF region snippet at the finding's location.
	PlanValue string `json:"planValue,omitempty" mapstructure:"planValue"`
}
