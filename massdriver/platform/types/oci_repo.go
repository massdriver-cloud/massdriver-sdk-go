package types

import "time"

// OciRepo is a Massdriver OCI repository — a named container in the
// organization's catalog that holds versioned OCI artifacts (bundles and
// resource types).
//
// The repository can be addressed two ways:
//   - As a GraphQL record: query/mutate via massdriver/platform/ocirepos
//     CRUD functions (Get, List, Create, Update, Delete).
//   - As an OCI registry endpoint: get an oras.Target via
//     ocirepos.Target(client, name) for pulling/pushing artifacts directly.
//
// `Description`, `Icon`, `SourceURL`, `Readme`, and `Changelog` are surfaced
// from the latest published release; they are nil/empty until the repository
// has at least one tag.
type OciRepo struct {
	ID           string         `json:"id" mapstructure:"id"`
	Name         string         `json:"name" mapstructure:"name"`
	Reference    string         `json:"reference,omitempty" mapstructure:"reference"`
	ArtifactType ArtifactType   `json:"artifactType" mapstructure:"-"`
	Attributes   map[string]any `json:"attributes,omitempty" mapstructure:"attributes,omitempty"`
	Description  string         `json:"description,omitempty" mapstructure:"description"`
	Icon         string         `json:"icon,omitempty" mapstructure:"icon"`
	SourceURL    string         `json:"sourceUrl,omitempty" mapstructure:"sourceUrl"`
	CreatedAt    time.Time      `json:"createdAt,omitzero" mapstructure:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt,omitzero" mapstructure:"updatedAt"`

	// Tags (newest version first) and ReleaseChannels hold the first page,
	// and are populated only by ocirepos.Get. A non-empty Next means more
	// exist; continue with ocirepos.IterTags or IterReleaseChannels, passing
	// Next as After.
	Tags            Page[OciRepoTag]            `json:"tags,omitzero" mapstructure:"-"`
	ReleaseChannels Page[OciRepoReleaseChannel] `json:"releaseChannels,omitzero" mapstructure:"-"`
	// LatestTag is the version the `latest` release channel resolves to: the
	// newest stable version. Empty until one is published. Populated only by
	// ocirepos.Get, independent of the page sizes.
	LatestTag string `json:"latestTag,omitempty" mapstructure:"-"`
}

// ArtifactType is the kind of artifact an [OciRepo] holds.
//
// The platform's wire surface is asymmetric: reads come back as either
// the enum name ("BUNDLE") or the OCI media type
// ("application/vnd.massdriver.bundle.v1+json") depending on the field;
// filter inputs require the media type. The SDK normalizes both to the
// enum constant ([ArtifactTypeBundle] etc.) so call-site code only ever
// sees one shape.
type ArtifactType string

const (
	// ArtifactTypeBundle is a Massdriver bundle.
	ArtifactTypeBundle ArtifactType = "BUNDLE"
	// ArtifactTypeResourceType is a Massdriver resource type.
	ArtifactTypeResourceType ArtifactType = "RESOURCE_TYPE"
)

// OciRepoTag is one published version in an [OciRepo].
type OciRepoTag struct {
	Tag       string    `json:"tag" mapstructure:"tag"`
	CreatedAt time.Time `json:"createdAt,omitzero" mapstructure:"createdAt"`
}

// OciRepoReleaseChannel is an auto-resolving version constraint on an
// [OciRepo]. Name is the constraint expression (e.g. "~1", "latest");
// Tag is the resolved semver the channel currently points to.
type OciRepoReleaseChannel struct {
	Name string `json:"name" mapstructure:"name"`
	Tag  string `json:"tag" mapstructure:"tag"`
}
