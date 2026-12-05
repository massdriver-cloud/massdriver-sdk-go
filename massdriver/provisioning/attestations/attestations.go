// Package attestations pushes in-toto attestations about the in-flight
// deployment to the Massdriver registry, as OCI referrers.
//
// The registry serves each deployment as a repo, `<org>/<deployment id>`,
// and each step of it as `<org>/<deployment id>/<step>`. The step is the
// step's path in the bundle's massdriver.yaml, `src` for a bundle with no
// steps. Each repo has one manifest, tagged `latest`, that an attestation
// names as its subject.
//
// Provenance is pushed to the deployment repo. Compliance and inventory are
// pushed to a step repo.
package attestations

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	oras "oras.land/oras-go/v2"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/client"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/ocirepos"
)

// Media types of an attestation layer. The manifest's artifactType is the
// same as its layer's.
const (
	// MediaTypeInToto is an unsigned in-toto Statement v1.
	MediaTypeInToto = "application/vnd.in-toto+json"
	// MediaTypeDSSE is a DSSE envelope whose payload is an in-toto
	// Statement v1.
	MediaTypeDSSE = "application/vnd.dsse.envelope.v1+json"
	// MediaTypeSigstoreBundle is a Sigstore bundle v0.3 that holds a DSSE
	// envelope.
	MediaTypeSigstoreBundle = "application/vnd.dev.sigstore.bundle.v0.3+json"
)

// Predicate types of Massdriver deployment attestations.
const (
	// PredicateTypeProvenance is SLSA provenance v1, about the whole
	// deployment.
	PredicateTypeProvenance = "https://slsa.dev/provenance/v1"
	// PredicateTypeCompliance is a compliance scan of one step's plan,
	// carrying the scanner's SARIF report.
	PredicateTypeCompliance = "https://massdriver.cloud/attestations/compliance/v1"
	// PredicateTypeInventory is the cloud resources one step manages.
	PredicateTypeInventory = "https://massdriver.cloud/attestations/inventory/v1"
)

// SubjectTag is the tag of the manifest each deployment and step repo
// serves, which every attestation names as its subject.
const SubjectTag = "latest"

// Service pushes attestations for one deployment.
type Service struct {
	repos        *ocirepos.Service
	deploymentID string
}

// NewService returns a [*Service] that pushes attestations for the given
// deployment with the client's credentials.
func NewService(c *client.Client, deploymentID string) *Service {
	return &Service{repos: ocirepos.New(c), deploymentID: deploymentID}
}

// Target returns the deployment repo when step is "", and the step's repo
// otherwise.
func (s *Service) Target(step string) (oras.Target, error) {
	if s.deploymentID == "" {
		return nil, errors.New("deployment ID is required")
	}
	name := s.deploymentID
	if step != "" {
		name += "/" + step
	}
	target, err := s.repos.Target(name)
	if err != nil {
		return nil, err
	}
	// The Massdriver registry serves the referrers API, so never fall back
	// to pushing a referrers index under a sha256-<digest> tag.
	if repo, ok := target.(*remote.Repository); ok {
		if err := repo.SetReferrersCapability(true); err != nil {
			return nil, fmt.Errorf("set referrers capability: %w", err)
		}
	}
	return target, nil
}

// PushInput is one attestation to push.
type PushInput struct {
	// Step is the bundle step the attestation is about. Leave it empty for
	// provenance, which is about the whole deployment.
	Step string
	// MediaType is MediaTypeInToto, MediaTypeDSSE, or
	// MediaTypeSigstoreBundle.
	MediaType string
	// Content is the statement, envelope, or bundle, as JSON.
	Content []byte
	// Annotations are set on the attestation's manifest.
	Annotations map[string]string
}

// Push pushes one attestation as a referrer of the deployment's or step's
// manifest and returns the attestation manifest's descriptor. The manifest
// records when it was pushed in "org.opencontainers.image.created", unless
// Annotations sets it, so pushing the same attestation again adds another
// referrer. With that annotation set, it returns the same descriptor.
func (s *Service) Push(ctx context.Context, input PushInput) (ocispec.Descriptor, error) {
	switch input.MediaType {
	case MediaTypeInToto, MediaTypeDSSE, MediaTypeSigstoreBundle:
	default:
		return ocispec.Descriptor{}, fmt.Errorf("unsupported attestation media type %q", input.MediaType)
	}
	if len(input.Content) == 0 {
		return ocispec.Descriptor{}, errors.New("attestation content is required")
	}

	repo, err := s.Target(input.Step)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	subject, err := s.subject(ctx, repo, input.Step)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	layer := ocispec.Descriptor{
		MediaType: input.MediaType,
		Digest:    digest.FromBytes(input.Content),
		Size:      int64(len(input.Content)),
	}
	if err := repo.Push(ctx, layer, bytes.NewReader(input.Content)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return ocispec.Descriptor{}, fmt.Errorf("push attestation layer to %s: %w", s.repoLabel(input.Step), err)
	}

	manifest, err := oras.PackManifest(ctx, repo, oras.PackManifestVersion1_1, input.MediaType, oras.PackManifestOptions{
		Layers:              []ocispec.Descriptor{layer},
		Subject:             &ocispec.Descriptor{MediaType: subject.MediaType, Digest: subject.Digest, Size: subject.Size},
		ManifestAnnotations: input.Annotations,
	})
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("push attestation manifest to %s: %w", s.repoLabel(input.Step), err)
	}
	return manifest, nil
}

// Subject returns the descriptor of the deployment's manifest when step is
// "", and of the step's manifest otherwise: the manifest the step's
// attestations are about.
func (s *Service) Subject(ctx context.Context, step string) (ocispec.Descriptor, error) {
	repo, err := s.Target(step)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	return s.subject(ctx, repo, step)
}

// subject fetches the manifest tagged SubjectTag rather than only resolving
// it, since a registry need not send the manifest's digest in a header, and
// the digest can then only be computed from the manifest itself.
func (s *Service) subject(ctx context.Context, target oras.Target, step string) (ocispec.Descriptor, error) {
	fetcher, ok := target.(registry.ReferenceFetcher)
	if !ok {
		desc, err := target.Resolve(ctx, SubjectTag)
		if err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("resolve attestation subject %s: %w", s.repoLabel(step), err)
		}
		return desc, nil
	}
	desc, rc, err := fetcher.FetchReference(ctx, SubjectTag)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolve attestation subject %s: %w", s.repoLabel(step), err)
	}
	if err := rc.Close(); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolve attestation subject %s: %w", s.repoLabel(step), err)
	}
	return desc, nil
}

func (s *Service) repoLabel(step string) string {
	if step == "" {
		return "deployment " + s.deploymentID
	}
	return "deployment " + s.deploymentID + " step " + step
}
