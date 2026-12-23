package ocirepos

import (
	"context"
	"fmt"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/gen"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

// Tag is one published version in a repository — alias of [types.OciRepoTag].
type Tag = types.OciRepoTag

// ReleaseChannel is an auto-resolving version constraint on a repository —
// alias of [types.OciRepoReleaseChannel].
type ReleaseChannel = types.OciRepoReleaseChannel

// GetTag returns the tag with exactly this version, in a single request,
// without paging through the repository's tags.
//
// version must be a valid semantic version: the server rejects anything else,
// including release channel names such as `latest` or `~1`, with an error that
// is not [gql.ErrNotFound]. Resolve channel names from [Service.Get]'s
// ReleaseChannels.
//
// Returns [gql.ErrNotFound] (wrapped, match with [errors.Is]) when the
// repository does not exist or has no such version.
func (s *Service) GetTag(ctx context.Context, repoID, version string) (*Tag, error) {
	resp, err := gen.GetOciRepoTag(ctx, s.client.GQLv2, s.client.Config.OrganizationID, repoID, version)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, err))
	}
	if resp.OciRepo.Id == "" {
		return nil, fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, gql.ErrNotFound)
	}
	// The server filter matches the version exactly and returns at most one
	// tag; trust it rather than re-comparing strings it may have normalized.
	if len(resp.OciRepo.Tags.Items) == 0 {
		return nil, fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, gql.ErrNotFound)
	}
	item := resp.OciRepo.Tags.Items[0]
	return &Tag{Tag: item.Tag, CreatedAt: item.CreatedAt}, nil
}
