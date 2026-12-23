package ocirepos_test

import (
	"errors"
	"testing"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/gqltest"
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
	if reqs[0].Variables["version"] != "0.1.3" {
		t.Errorf("version = %v, want 0.1.3", reqs[0].Variables["version"])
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
