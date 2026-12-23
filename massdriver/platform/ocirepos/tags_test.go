package ocirepos_test

import (
	"errors"
	"testing"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/gqltest"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/ocirepos"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

func tagsResponse(next string, tags ...string) gqltest.Response {
	items := make([]map[string]any, 0, len(tags))
	for _, tag := range tags {
		items = append(items, map[string]any{"tag": tag})
	}
	cursor := map[string]any{}
	if next != "" {
		cursor["next"] = next
	}
	return gqltest.RespondWithData(map[string]any{
		"ociRepo": map[string]any{
			"id":   "aws-aurora-postgres",
			"tags": map[string]any{"cursor": cursor, "items": items},
		},
	})
}

func TestGetTag(t *testing.T) {
	gqlClient := gqltest.NewClient(tagsResponse("", "0.1.3"))

	got, err := newService(gqlClient).GetTag(t.Context(), "aws-aurora-postgres", "0.1.3")
	if err != nil {
		t.Fatalf("GetTag: %v", err)
	}
	if got.Tag != "0.1.3" {
		t.Errorf("Tag = %q, want 0.1.3", got.Tag)
	}

	reqs := gqlClient.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	filter, ok := reqs[0].Variables["filter"].(map[string]any)
	if !ok || filter["version"] != "0.1.3" {
		t.Errorf("filter = %v, want version=0.1.3", reqs[0].Variables["filter"])
	}
}

func TestGetTag_NotFound(t *testing.T) {
	tests := []struct {
		name string
		resp gqltest.Response
	}{
		{"no such version", tagsResponse("")},
		{"no such repository", gqltest.RespondWithData(map[string]any{"ociRepo": nil})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newService(gqltest.NewClient(tt.resp)).GetTag(t.Context(), "aws-aurora-postgres", "9.9.9")
			if !errors.Is(err, gql.ErrNotFound) {
				t.Fatalf("GetTag err = %v, want gql.ErrNotFound", err)
			}
		})
	}
}

func TestIterTags_AutoPaginatesWithChannel(t *testing.T) {
	gqlClient := gqltest.NewClient(
		tagsResponse("cursor-page-2", "0.3.0-dev.2", "0.3.0-dev.1"),
		tagsResponse("", "0.2.0-dev.9"),
	)

	got, err := types.Collect(newService(gqlClient).IterTags(t.Context(), "aws-aurora-postgres", ocirepos.ListTagsInput{Channel: ocirepos.ChannelDev}))
	if err != nil {
		t.Fatalf("IterTags: %v", err)
	}
	want := []string{"0.3.0-dev.2", "0.3.0-dev.1", "0.2.0-dev.9"}
	if len(got) != len(want) {
		t.Fatalf("got %d tags, want %d", len(got), len(want))
	}
	for i, tag := range want {
		if got[i].Tag != tag {
			t.Errorf("tag %d = %q, want %q", i, got[i].Tag, tag)
		}
	}

	reqs := gqlClient.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	for i, req := range reqs {
		filter, ok := req.Variables["filter"].(map[string]any)
		if !ok || filter["channel"] != "DEV" {
			t.Errorf("request %d filter = %v, want channel=DEV", i+1, req.Variables["filter"])
		}
	}
	cursor, ok := reqs[1].Variables["cursor"].(map[string]any)
	if !ok || cursor["next"] != "cursor-page-2" {
		t.Errorf("page 2 cursor = %v, want next=cursor-page-2", reqs[1].Variables["cursor"])
	}
}

func TestIterTags_NotFound(t *testing.T) {
	gqlClient := gqltest.NewClient(gqltest.RespondWithData(map[string]any{"ociRepo": nil}))

	_, err := types.Collect(newService(gqlClient).IterTags(t.Context(), "missing", ocirepos.ListTagsInput{}))
	if !errors.Is(err, gql.ErrNotFound) {
		t.Fatalf("IterTags err = %v, want gql.ErrNotFound", err)
	}
}

func TestIterReleaseChannels_AutoPaginates(t *testing.T) {
	page := func(next string, names ...string) gqltest.Response {
		items := make([]map[string]any, 0, len(names))
		for _, name := range names {
			items = append(items, map[string]any{"name": name, "tag": "0.1.3"})
		}
		cursor := map[string]any{}
		if next != "" {
			cursor["next"] = next
		}
		return gqltest.RespondWithData(map[string]any{
			"ociRepo": map[string]any{
				"id":              "aws-aurora-postgres",
				"releaseChannels": map[string]any{"cursor": cursor, "items": items},
			},
		})
	}
	gqlClient := gqltest.NewClient(page("cursor-page-2", "latest", "~0"), page("", "~0.1"))

	got, err := types.Collect(newService(gqlClient).IterReleaseChannels(t.Context(), "aws-aurora-postgres", ocirepos.ListReleaseChannelsInput{}))
	if err != nil {
		t.Fatalf("IterReleaseChannels: %v", err)
	}
	if len(got) != 3 || got[2].Name != "~0.1" || got[2].Tag != "0.1.3" {
		t.Fatalf("got %v, want 3 channels ending in ~0.1 -> 0.1.3", got)
	}
	if reqs := gqlClient.Requests(); len(reqs) != 2 {
		t.Errorf("expected 2 requests, got %d", len(reqs))
	}
}

func TestIterTags_NoChannelSendsNoFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(tagsResponse("", "0.1.3"))

	if _, err := types.Collect(newService(gqlClient).IterTags(t.Context(), "aws-aurora-postgres", ocirepos.ListTagsInput{})); err != nil {
		t.Fatalf("IterTags: %v", err)
	}
	if filter, ok := gqlClient.Requests()[0].Variables["filter"]; ok {
		t.Errorf("filter = %v, want omitted", filter)
	}
}
