package types_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

func TestOciRepoJSON_OmitsUnfetchedPages(t *testing.T) {
	tests := []struct {
		name    string
		repo    types.OciRepo
		want    []string
		notWant []string
	}{
		{
			name:    "listed repo without tags or channels",
			repo:    types.OciRepo{ID: "aws-rds"},
			notWant: []string{`"tags"`, `"releaseChannels"`, `"latestTag"`},
		},
		{
			name: "repo from Get with a first page",
			repo: types.OciRepo{
				ID:        "aws-rds",
				Tags:      types.Page[types.OciRepoTag]{Items: []types.OciRepoTag{{Tag: "0.1.3"}}, Next: "c2"},
				LatestTag: "0.1.3",
			},
			want: []string{`"tags":{"items":[{"tag":"0.1.3"}],"next":"c2"}`, `"latestTag":"0.1.3"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.repo)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("JSON %s missing %s", b, w)
				}
			}
			for _, nw := range tt.notWant {
				if strings.Contains(string(b), nw) {
					t.Errorf("JSON %s should not contain %s", b, nw)
				}
			}
		})
	}
}
