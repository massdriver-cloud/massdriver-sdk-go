package ocirepos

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

// Tag is one published version in a repository — alias of [types.OciRepoTag].
type Tag = types.OciRepoTag

// ReleaseChannel is an auto-resolving version constraint on a repository —
// alias of [types.OciRepoReleaseChannel].
type ReleaseChannel = types.OciRepoReleaseChannel

// Channel narrows tags or release channels to stable releases or
// development builds.
type Channel string

const (
	// ChannelStable selects releases with no pre-release suffix, and the
	// `latest`, `~1` and `~1.2` release channels.
	ChannelStable Channel = "STABLE"
	// ChannelDev selects pre-release builds, and the `latest+dev`,
	// `~1+dev` and `~1.2+dev` release channels.
	ChannelDev Channel = "DEV"
)

// ListTagsInput controls a [Service.IterTags]/[Service.ListTagsPage] call.
// Zero value lists every tag, newest version first.
type ListTagsInput struct {
	// Channel, when set, returns only stable or only development tags.
	Channel Channel
	// PageSize sets the cursor page size (1..100). Zero uses the server
	// default.
	PageSize int
	// After is the opaque cursor from a prior [types.Page].Next, selecting
	// which page to start from. Empty starts at the first page.
	After string
}

// ListReleaseChannelsInput controls a [Service.IterReleaseChannels]/
// [Service.ListReleaseChannelsPage] call. Zero value lists every channel.
type ListReleaseChannelsInput struct {
	// Channel, when set, returns only stable or only development channels.
	Channel Channel
	// PageSize sets the cursor page size (1..100). Zero uses the server
	// default.
	PageSize int
	// After is the opaque cursor from a prior [types.Page].Next, selecting
	// which page to start from. Empty starts at the first page.
	After string
}

// GetTag returns the tag with exactly this version, in a single request.
// version must be a valid semantic version: the server rejects anything else,
// including release channel names such as `latest` or `~1`, with an error that
// is not [gql.ErrNotFound]. Resolve channel names with [Service.Get] or
// [Service.IterReleaseChannels].
//
// Returns [gql.ErrNotFound] (wrapped, match with [errors.Is]) when the
// repository does not exist or has no such version.
func (s *Service) GetTag(ctx context.Context, repoID, version string) (*Tag, error) {
	resp, err := gen.ListOciRepoTags(ctx, s.client.GQLv2, s.client.Config.OrganizationID, repoID, &gen.OciRepoTagsFilter{Version: version}, nil)
	if err != nil {
		return nil, gql.ClassifyError(fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, err))
	}
	if resp.OciRepo.Id == "" {
		return nil, fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, gql.ErrNotFound)
	}
	for _, item := range resp.OciRepo.Tags.Items {
		if item.Tag == version {
			return &Tag{Tag: item.Tag, CreatedAt: item.CreatedAt}, nil
		}
	}
	return nil, fmt.Errorf("get oci repo %s tag %s: %w", repoID, version, gql.ErrNotFound)
}

// IterTags returns a lazy [iter.Seq2] over the repository's tags, newest
// version first, fetching pages on demand. Breaking out of the loop stops
// requesting further pages. The yielded error is non-nil exactly once, on a
// failed page fetch, after which iteration stops.
//
// Yields [gql.ErrNotFound] (wrapped) when no repository with the given ID
// exists. To buffer every tag into a slice, wrap with [types.Collect].
func (s *Service) IterTags(ctx context.Context, repoID string, input ListTagsInput) iter.Seq2[Tag, error] {
	return paging.Iter(ctx, input.After, s.tagsPage(repoID, input))
}

// ListTagsPage returns a single page of the repository's tags. input.After
// (an opaque cursor from a prior page's Next) selects which page.
func (s *Service) ListTagsPage(ctx context.Context, repoID string, input ListTagsInput) (types.Page[Tag], error) {
	return s.tagsPage(repoID, input)(ctx, input.After)
}

func (s *Service) tagsPage(repoID string, input ListTagsInput) paging.FetchFunc[Tag] {
	var filter *gen.OciRepoTagsFilter
	if input.Channel != "" {
		filter = &gen.OciRepoTagsFilter{Channel: gen.OciRepoChannel(input.Channel)}
	}
	return paging.DecodeFetch[Tag](input.PageSize, "oci repo tag", func(ctx context.Context, cursor *scalars.Cursor) (paging.RawPage, error) {
		resp, err := gen.ListOciRepoTags(ctx, s.client.GQLv2, s.client.Config.OrganizationID, repoID, filter, cursor)
		if err != nil {
			return paging.RawPage{}, gql.ClassifyError(fmt.Errorf("list oci repo %s tags: %w", repoID, err))
		}
		if resp.OciRepo.Id == "" {
			return paging.RawPage{}, fmt.Errorf("list oci repo %s tags: %w", repoID, gql.ErrNotFound)
		}
		return paging.RawPage{
			Items:    resp.OciRepo.Tags.Items,
			Next:     resp.OciRepo.Tags.Cursor.Next,
			Previous: resp.OciRepo.Tags.Cursor.Previous,
		}, nil
	})
}

// IterReleaseChannels returns a lazy [iter.Seq2] over the repository's
// release channels, fetching pages on demand. Breaking out of the loop stops
// requesting further pages. The yielded error is non-nil exactly once, on a
// failed page fetch, after which iteration stops.
//
// Yields [gql.ErrNotFound] (wrapped) when no repository with the given ID
// exists. To buffer every channel into a slice, wrap with [types.Collect].
func (s *Service) IterReleaseChannels(ctx context.Context, repoID string, input ListReleaseChannelsInput) iter.Seq2[ReleaseChannel, error] {
	return paging.Iter(ctx, input.After, s.releaseChannelsPage(repoID, input))
}

// ListReleaseChannelsPage returns a single page of the repository's release
// channels. input.After (an opaque cursor from a prior page's Next) selects
// which page.
func (s *Service) ListReleaseChannelsPage(ctx context.Context, repoID string, input ListReleaseChannelsInput) (types.Page[ReleaseChannel], error) {
	return s.releaseChannelsPage(repoID, input)(ctx, input.After)
}

func (s *Service) releaseChannelsPage(repoID string, input ListReleaseChannelsInput) paging.FetchFunc[ReleaseChannel] {
	var filter *gen.OciRepoReleaseChannelsFilter
	if input.Channel != "" {
		filter = &gen.OciRepoReleaseChannelsFilter{Channel: gen.OciRepoChannel(input.Channel)}
	}
	return paging.DecodeFetch[ReleaseChannel](input.PageSize, "oci repo release channel", func(ctx context.Context, cursor *scalars.Cursor) (paging.RawPage, error) {
		resp, err := gen.ListOciRepoReleaseChannels(ctx, s.client.GQLv2, s.client.Config.OrganizationID, repoID, filter, cursor)
		if err != nil {
			return paging.RawPage{}, gql.ClassifyError(fmt.Errorf("list oci repo %s release channels: %w", repoID, err))
		}
		if resp.OciRepo.Id == "" {
			return paging.RawPage{}, fmt.Errorf("list oci repo %s release channels: %w", repoID, gql.ErrNotFound)
		}
		return paging.RawPage{
			Items:    resp.OciRepo.ReleaseChannels.Items,
			Next:     resp.OciRepo.ReleaseChannels.Cursor.Next,
			Previous: resp.OciRepo.ReleaseChannels.Cursor.Previous,
		}, nil
	})
}
