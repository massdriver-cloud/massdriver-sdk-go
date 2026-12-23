package ocirepos_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"oras.land/oras-go/v2/registry/remote"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/config"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/gql/gqltest"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/client"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/ocirepos"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
)

// newService builds a *ocirepos.Service backed by the provided gqltest mock,
// preconfigured with an organization ID, base URL, and bearer credentials so
// the wrapper has enough context for both the GraphQL CRUD and Target paths.
func newService(gqlClient *gqltest.Client) *ocirepos.Service {
	return ocirepos.New(&client.Client{
		Config: config.Config{
			OrganizationID: "my-org",
			URL:            "https://api.massdriver.cloud",
			Credentials:    config.Credentials{AuthHeaderValue: "Bearer test-token"},
		},
		GQLv2: gqlClient,
	})
}

func TestGet(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepo": map[string]any{
				"id":           "aws-aurora-postgres",
				"name":         "aws-aurora-postgres",
				"reference":    "api.massdriver.cloud/my-org/aws-aurora-postgres",
				"artifactType": "application/vnd.massdriver.bundle.v1+json",
				"attributes":   map[string]any{"team": "platform"},
			},
		}),
	)
	got, err := newService(gqlClient).Get(t.Context(), "aws-aurora-postgres", ocirepos.GetInput{})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != "aws-aurora-postgres" {
		t.Errorf("ID = %q, want aws-aurora-postgres", got.ID)
	}
	if got.Reference != "api.massdriver.cloud/my-org/aws-aurora-postgres" {
		t.Errorf("Reference = %q, want api.massdriver.cloud/my-org/aws-aurora-postgres", got.Reference)
	}
	if got.Attributes["team"] != "platform" {
		t.Errorf("Attributes[team] = %v, want platform", got.Attributes["team"])
	}
}

func TestGet_PagesOfTagsAndChannels(t *testing.T) {
	gqlClient := gqltest.NewClient(gqltest.RespondWithData(map[string]any{
		"ociRepo": map[string]any{
			"id":           "aws-aurora-postgres",
			"name":         "aws-aurora-postgres",
			"artifactType": "application/vnd.massdriver.bundle.v1+json",
			"tags": map[string]any{
				"cursor": map[string]any{"next": "tags-page-3", "previous": "tags-page-1"},
				"items":  []map[string]any{{"tag": "0.3.0-dev.1"}, {"tag": "0.1.3"}},
			},
			"releaseChannels": map[string]any{
				"cursor": map[string]any{},
				"items":  []map[string]any{{"name": "latest", "tag": "0.1.3"}},
			},
			"latest": map[string]any{
				"items": []map[string]any{{"tag": "0.1.3"}},
			},
		},
	}))

	got, err := newService(gqlClient).Get(t.Context(), "aws-aurora-postgres", ocirepos.GetInput{TagsPageSize: 2, TagsAfter: "tags-page-1", ChannelsPageSize: 5})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(got.Tags.Items) != 2 || got.Tags.Next != "tags-page-3" || got.Tags.Previous != "tags-page-1" {
		t.Errorf("Tags = %+v, want 2 items, Next=tags-page-3, Previous=tags-page-1", got.Tags)
	}
	if len(got.ReleaseChannels.Items) != 1 || got.ReleaseChannels.Next != "" || got.ReleaseChannels.Previous != "" {
		t.Errorf("ReleaseChannels = %+v, want 1 item and no cursors", got.ReleaseChannels)
	}
	if got.LatestTag != "0.1.3" {
		t.Errorf("LatestTag = %q, want 0.1.3 (newest stable, not the newest tag)", got.LatestTag)
	}

	reqs := gqlClient.Requests()
	tagsCursor, _ := reqs[0].Variables["tagsCursor"].(map[string]any)
	channelsCursor, _ := reqs[0].Variables["channelsCursor"].(map[string]any)
	if tagsCursor["limit"] != float64(2) || tagsCursor["next"] != "tags-page-1" {
		t.Errorf("tagsCursor = %v, want limit 2 and next tags-page-1", reqs[0].Variables["tagsCursor"])
	}
	if channelsCursor["limit"] != float64(5) || channelsCursor["next"] != nil {
		t.Errorf("channelsCursor = %v, want limit 5 and no next", reqs[0].Variables["channelsCursor"])
	}
}

// TestGet_EmptyRepo covers a repository with nothing published: no LatestTag,
// and empty (not absent) pages, so JSON shows `items: []` as fetched.
func TestGet_EmptyRepo(t *testing.T) {
	gqlClient := gqltest.NewClient(gqltest.RespondWithData(map[string]any{
		"ociRepo": map[string]any{
			"id":              "aws-aurora-postgres",
			"artifactType":    "application/vnd.massdriver.bundle.v1+json",
			"tags":            map[string]any{"cursor": map[string]any{}, "items": []any{}},
			"releaseChannels": map[string]any{"cursor": map[string]any{}, "items": []any{}},
			"latest":          map[string]any{"items": []any{}},
		},
	}))

	got, err := newService(gqlClient).Get(t.Context(), "aws-aurora-postgres", ocirepos.GetInput{})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.LatestTag != "" {
		t.Errorf("LatestTag = %q, want empty", got.LatestTag)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, want := range []string{`"tags":{"items":[]}`, `"releaseChannels":{"items":[]}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("JSON %s missing %s", b, want)
		}
	}
}

// TestGet_NotFound confirms the wrapper surfaces gql.ErrNotFound when the
// API returns null for a missing repository (the schema's `ociRepo` field is
// nullable, so a 404 manifests as a zero-valued struct on the wire).
func TestGet_NotFound(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepo": nil,
		}),
	)
	_, err := newService(gqlClient).Get(t.Context(), "missing", ocirepos.GetInput{})
	if !errors.Is(err, gql.ErrNotFound) {
		t.Errorf("err = %v, want it to wrap gql.ErrNotFound", err)
	}
}

func TestList_NoFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepos": map[string]any{
				"cursor": map[string]any{},
				"items": []map[string]any{
					{"id": "aws-aurora-postgres", "name": "aws-aurora-postgres", "artifactType": "application/vnd.massdriver.bundle.v1+json"},
					{"id": "aws-s3-bucket", "name": "aws-s3-bucket", "artifactType": "application/vnd.massdriver.bundle.v1+json"},
				},
			},
		}),
	)

	got, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d repos, want 2", len(got))
	}

	// With zero ListInput, filter and sort variables should be omitted
	// (sent as null). The wrapper returning nil for both is what produces
	// that on the wire.
	vars := gqlClient.Requests()[0].Variables
	if vars["filter"] != nil {
		t.Errorf("filter variable should be null for empty ListInput, got %v", vars["filter"])
	}
	if vars["sort"] != nil {
		t.Errorf("sort variable should be null for empty ListInput, got %v", vars["sort"])
	}
}

func TestList_WithNameFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepos": map[string]any{
				"cursor": map[string]any{},
				"items": []map[string]any{
					{"id": "aws-rds", "name": "aws-rds", "artifactType": "application/vnd.massdriver.bundle.v1+json"},
				},
			},
		}),
	)

	_, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{
		NameStartsWith: "aws-",
	}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	// The wrapper must translate NameStartsWith into the nested
	// filter.name.startsWith path on the wire.
	vars := gqlClient.Requests()[0].Variables
	filter, ok := vars["filter"].(map[string]any)
	if !ok {
		t.Fatalf("filter = %v, want map", vars["filter"])
	}
	name, ok := filter["name"].(map[string]any)
	if !ok {
		t.Fatalf("filter.name = %v, want map", filter["name"])
	}
	if name["startsWith"] != "aws-" {
		t.Errorf("filter.name.startsWith = %v, want aws-", name["startsWith"])
	}
}

func TestList_WithArtifactTypeFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepos": map[string]any{
				"cursor": map[string]any{},
				"items": []map[string]any{
					{"id": "aws-vpc", "name": "aws-vpc", "artifactType": "application/vnd.massdriver.resource-type.v1+json"},
				},
			},
		}),
	)

	got, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{
		ArtifactType: ocirepos.ArtifactTypeResourceType,
	}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	// The filter input demands the OCI media-type string, not the enum name —
	// the wrapper must translate the typed constant at the wire.
	vars := gqlClient.Requests()[0].Variables
	filter, ok := vars["filter"].(map[string]any)
	if !ok {
		t.Fatalf("filter = %v, want map", vars["filter"])
	}
	if filter["artifactType"] != "application/vnd.massdriver.resource-type.v1+json" {
		t.Errorf("filter.artifactType = %v, want application/vnd.massdriver.resource-type.v1+json", filter["artifactType"])
	}

	// Reads return the media type; the wrapper normalizes it back to the
	// typed constant.
	if len(got) != 1 {
		t.Fatalf("got %d repos, want 1", len(got))
	}
	if got[0].ArtifactType != ocirepos.ArtifactTypeResourceType {
		t.Errorf("ArtifactType = %q, want %q", got[0].ArtifactType, ocirepos.ArtifactTypeResourceType)
	}
}

// The server rejects `projectId: ""` as an unknown project, and treats
// `viewer: false` as "only repositories seen through a project grant", so a
// filter must leave both keys off unless the caller asked for them.
func TestList_FilterOmitsUnsetProjectAndViewer(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepos": map[string]any{"cursor": map[string]any{}, "items": []map[string]any{}},
		}),
	)

	if _, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{
		ArtifactType: ocirepos.ArtifactTypeBundle,
	})); err != nil {
		t.Fatalf("List: %v", err)
	}

	filter, ok := gqlClient.Requests()[0].Variables["filter"].(map[string]any)
	if !ok {
		t.Fatalf("filter = %v, want map", gqlClient.Requests()[0].Variables["filter"])
	}
	for _, key := range []string{"projectId", "viewer"} {
		if v, present := filter[key]; present {
			t.Errorf("filter.%s = %#v, want key absent", key, v)
		}
	}
}

func TestList_WithCreatedAtAndAttributesFilter(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepos": map[string]any{
				"cursor": map[string]any{},
				"items":  []map[string]any{{"id": "aws-vpc", "name": "aws-vpc"}},
			},
		}),
	)

	_, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{
		CreatedAfter: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		Attributes:   []types.AttributeFilter{{Key: "team", In: []string{"platform", "data"}}},
	}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	reqs := gqlClient.Requests()
	filter, _ := reqs[0].Variables["filter"].(map[string]any)
	created, _ := filter["createdAt"].(map[string]any)
	if created["gte"] == nil {
		t.Errorf("createdAt = %v, want gte set", created)
	}
	attrs, _ := filter["attributes"].([]any)
	if len(attrs) != 1 {
		t.Fatalf("attributes = %v, want 1 entry", attrs)
	}
	attr, _ := attrs[0].(map[string]any)
	if attr["key"] != "team" {
		t.Errorf("attributes[0].key = %v, want team", attr["key"])
	}
}

func TestList_AutoPaginates(t *testing.T) {
	// Page 1: 2 items + next cursor.
	page1 := gqltest.RespondWithData(map[string]any{
		"ociRepos": map[string]any{
			"cursor": map[string]any{"next": "cursor-page-2"},
			"items": []map[string]any{
				{"id": "aws-rds", "name": "aws-rds"},
				{"id": "aws-s3", "name": "aws-s3"},
			},
		},
	})
	// Page 2: 1 item, no next cursor — terminates the loop.
	page2 := gqltest.RespondWithData(map[string]any{
		"ociRepos": map[string]any{
			"cursor": map[string]any{},
			"items": []map[string]any{
				{"id": "azure-blob", "name": "azure-blob"},
			},
		},
	})
	gqlClient := gqltest.NewClient(page1, page2)

	got, err := types.Collect(newService(gqlClient).Iter(t.Context(), ocirepos.ListInput{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d repos, want 3 (across two pages)", len(got))
	}

	reqs := gqlClient.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 paginated requests, got %d", len(reqs))
	}
	// Page 2 must carry the cursor handed back from page 1.
	cursor, ok := reqs[1].Variables["cursor"].(map[string]any)
	if !ok {
		t.Fatalf("page 2 cursor = %v, want map", reqs[1].Variables["cursor"])
	}
	if cursor["next"] != "cursor-page-2" {
		t.Errorf("page 2 cursor.next = %v, want cursor-page-2", cursor["next"])
	}
	if gqlClient.Pending() != 0 {
		t.Errorf("Pending = %d, want 0 (all queued responses consumed)", gqlClient.Pending())
	}
}

func TestCreate(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"createOciRepo": map[string]any{
				"result": map[string]any{
					"id":           "new-repo",
					"name":         "new-repo",
					"artifactType": "application/vnd.massdriver.bundle.v1+json",
				},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).Create(t.Context(), ocirepos.CreateInput{
		ID:           "new-repo",
		ArtifactType: ocirepos.ArtifactTypeBundle,
		Attributes:   map[string]any{"team": "platform"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.ID != "new-repo" {
		t.Errorf("ID = %q, want new-repo", got.ID)
	}

	// CreateOciRepoInput.attributes is JSON-scalar-encoded by the genqlient
	// scalars marshaler — verify the input round-trips through that path.
	vars := gqlClient.Requests()[0].Variables
	input, ok := vars["input"].(map[string]any)
	if !ok {
		t.Fatalf("input = %v, want map", vars["input"])
	}
	if input["id"] != "new-repo" {
		t.Errorf("input.id = %v, want new-repo", input["id"])
	}
	if input["artifactType"] != "BUNDLE" {
		t.Errorf("input.artifactType = %v, want BUNDLE", input["artifactType"])
	}
}

func TestCreate_ResourceType(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"createOciRepo": map[string]any{
				"result": map[string]any{
					"id":           "aws-vpc",
					"name":         "aws-vpc",
					"artifactType": "application/vnd.massdriver.resource-type.v1+json",
				},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).Create(t.Context(), ocirepos.CreateInput{
		ID:           "aws-vpc",
		ArtifactType: ocirepos.ArtifactTypeResourceType,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.ArtifactType != ocirepos.ArtifactTypeResourceType {
		t.Errorf("ArtifactType = %q, want %q", got.ArtifactType, ocirepos.ArtifactTypeResourceType)
	}

	// Unlike the list filter, the create input takes the enum name directly.
	input, ok := gqlClient.Requests()[0].Variables["input"].(map[string]any)
	if !ok {
		t.Fatalf("input = %v, want map", gqlClient.Requests()[0].Variables["input"])
	}
	if input["artifactType"] != "RESOURCE_TYPE" {
		t.Errorf("input.artifactType = %v, want RESOURCE_TYPE", input["artifactType"])
	}
}

func TestCreate_ValidationFailure(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"createOciRepo": map[string]any{
				"result":     nil,
				"successful": false,
				"messages": []map[string]any{
					{"code": "format", "field": "id", "message": "id must be lowercase"},
				},
			},
		}),
	)

	_, err := newService(gqlClient).Create(t.Context(), ocirepos.CreateInput{
		ID:           "INVALID",
		ArtifactType: ocirepos.ArtifactTypeBundle,
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	mf, ok := gql.AsMutationFailedError(err)
	if !ok {
		t.Fatalf("expected *gql.MutationFailedError, got %T: %v", err, err)
	}
	if mf.Op != "create oci repo" {
		t.Errorf("Op = %q, want create oci repo", mf.Op)
	}
}

func TestUpdate(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"updateOciRepo": map[string]any{
				"result": map[string]any{
					"id":   "aws-rds",
					"name": "aws-rds",
				},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).Update(t.Context(), "aws-rds", ocirepos.UpdateInput{
		Attributes: map[string]any{"team": "data"},
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got.ID != "aws-rds" {
		t.Errorf("ID = %q, want aws-rds", got.ID)
	}
}

func TestDelete(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"deleteOciRepo": map[string]any{
				"result":     map[string]any{"id": "aws-rds", "name": "aws-rds"},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).Delete(t.Context(), "aws-rds")
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got.ID != "aws-rds" {
		t.Errorf("ID = %q, want aws-rds", got.ID)
	}
}

// TestTarget covers the non-GraphQL path: the function should produce a
// usable oras.Target wired with the expected registry/repo path, auth
// header, and the PlainHTTP flag toggled appropriately for http vs https.
func TestTarget(t *testing.T) {
	tests := []struct {
		name          string
		url           string
		repo          string
		wantRegistry  string
		wantRepoPath  string
		wantPlainHTTP bool
	}{
		{
			name:          "https",
			url:           "https://registry.example.com",
			repo:          "aws-aurora-postgres",
			wantRegistry:  "registry.example.com",
			wantRepoPath:  "test-org/aws-aurora-postgres",
			wantPlainHTTP: false,
		},
		{
			name:          "http enables PlainHTTP",
			url:           "http://localhost:9000",
			repo:          "local-bundle",
			wantRegistry:  "localhost:9000",
			wantRepoPath:  "test-org/local-bundle",
			wantPlainHTTP: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := ocirepos.New(&client.Client{
				Config: config.Config{
					OrganizationID: "test-org",
					URL:            tt.url,
					Credentials:    config.Credentials{AuthHeaderValue: "Bearer test-token"},
				},
			})
			target, err := svc.Target(tt.repo)
			if err != nil {
				t.Fatalf("Target: %v", err)
			}
			remoteRepo, ok := target.(*remote.Repository)
			if !ok {
				t.Fatalf("target type = %T, want *remote.Repository", target)
			}
			if remoteRepo.Reference.Registry != tt.wantRegistry {
				t.Errorf("registry = %q, want %q", remoteRepo.Reference.Registry, tt.wantRegistry)
			}
			if remoteRepo.Reference.Repository != tt.wantRepoPath {
				t.Errorf("repo path = %q, want %q", remoteRepo.Reference.Repository, tt.wantRepoPath)
			}
			if remoteRepo.PlainHTTP != tt.wantPlainHTTP {
				t.Errorf("PlainHTTP = %v, want %v", remoteRepo.PlainHTTP, tt.wantPlainHTTP)
			}
			if remoteRepo.Client == nil {
				t.Error("expected auth client to be set")
			}
		})
	}
}

func TestTarget_BadURL(t *testing.T) {
	svc := ocirepos.New(&client.Client{
		Config: config.Config{
			OrganizationID: "test-org",
			URL:            "://bad-url",
			Credentials:    config.Credentials{AuthHeaderValue: "Bearer test-token"},
		},
	})
	if _, err := svc.Target("anything"); err == nil {
		t.Error("expected error from malformed URL, got nil")
	}
}

func TestCreateGrant_WildcardRecipients(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"createRepoGrant": map[string]any{
				"result": map[string]any{
					"id":                  "g-1",
					"action":              "repo:pull",
					"recipientConditions": "*",
				},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).CreateGrant(t.Context(), "aws-rds", ocirepos.CreateGrantInput{
		Action:              "repo:pull",
		RecipientConditions: nil, // wildcard
	})
	if err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	if got.Action != "repo:pull" {
		t.Errorf("Action = %q, want repo:pull", got.Action)
	}
	if got.RecipientConditions != nil {
		t.Errorf("RecipientConditions = %v, want nil (wildcard)", got.RecipientConditions)
	}
	// The nil conditions must reach the wire as the "*" wildcard string.
	input, ok := gqlClient.Requests()[0].Variables["input"].(map[string]any)
	if !ok {
		t.Fatalf("input = %v, want map", gqlClient.Requests()[0].Variables["input"])
	}
	if input["recipientConditions"] != "*" {
		t.Errorf("wire recipientConditions = %v, want *", input["recipientConditions"])
	}
}

func TestCreateGrant_AttributeRecipients(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"createRepoGrant": map[string]any{
				"result": map[string]any{
					"id":                  "g-2",
					"action":              "repo:pull",
					"recipientConditions": `{"team":["platform"]}`,
				},
				"successful": true,
			},
		}),
	)

	got, err := newService(gqlClient).CreateGrant(t.Context(), "aws-rds", ocirepos.CreateGrantInput{
		Action: "repo:pull",
		RecipientConditions: types.PolicyConditions{
			"team": []string{"platform"},
		},
	})
	if err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	if teams := got.RecipientConditions["team"]; len(teams) != 1 || teams[0] != "platform" {
		t.Errorf("RecipientConditions[team] = %v, want [platform]", teams)
	}
}

func TestDeleteGrant(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"deleteGrant": map[string]any{
				"result":     map[string]any{"id": "g-1", "action": "repo:pull"},
				"successful": true,
			},
		}),
	)

	if err := newService(gqlClient).DeleteGrant(t.Context(), "g-1"); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if op := gqlClient.Requests()[0].OpName; op != "DeleteGrant" {
		t.Errorf("OpName = %q, want DeleteGrant", op)
	}
}

func TestIterGrants_AutoPaginates(t *testing.T) {
	// Page 1: 2 grants + next cursor.
	page1 := gqltest.RespondWithData(map[string]any{
		"ociRepo": map[string]any{
			"id": "aws-rds",
			"grants": map[string]any{
				"cursor": map[string]any{"next": "cursor-page-2"},
				"items": []map[string]any{
					{"id": "g-1", "action": "repo:pull", "recipientConditions": "*"},
					{"id": "g-2", "action": "repo:pull", "recipientConditions": `{"team":["platform"]}`},
				},
			},
		},
	})
	// Page 2: 1 grant, no next cursor — terminates the loop.
	page2 := gqltest.RespondWithData(map[string]any{
		"ociRepo": map[string]any{
			"id": "aws-rds",
			"grants": map[string]any{
				"cursor": map[string]any{},
				"items": []map[string]any{
					{"id": "g-3", "action": "repo:pull", "recipientConditions": "*"},
				},
			},
		},
	})
	gqlClient := gqltest.NewClient(page1, page2)

	got, err := types.Collect(newService(gqlClient).IterGrants(t.Context(), "aws-rds", ocirepos.ListGrantsInput{}))
	if err != nil {
		t.Fatalf("IterGrants: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d grants, want 3 (across two pages)", len(got))
	}
	if got[0].RecipientConditions != nil {
		t.Errorf("grant 0 RecipientConditions = %v, want nil (wildcard)", got[0].RecipientConditions)
	}
	if teams := got[1].RecipientConditions["team"]; len(teams) != 1 || teams[0] != "platform" {
		t.Errorf("grant 1 RecipientConditions[team] = %v, want [platform]", teams)
	}

	reqs := gqlClient.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 paginated requests, got %d", len(reqs))
	}
	// Page 2 must carry the cursor handed back from page 1.
	cursor, ok := reqs[1].Variables["cursor"].(map[string]any)
	if !ok {
		t.Fatalf("page 2 cursor = %v, want map", reqs[1].Variables["cursor"])
	}
	if cursor["next"] != "cursor-page-2" {
		t.Errorf("page 2 cursor.next = %v, want cursor-page-2", cursor["next"])
	}
	if gqlClient.Pending() != 0 {
		t.Errorf("Pending = %d, want 0 (all queued responses consumed)", gqlClient.Pending())
	}
}

func TestIterGrants_NotFound(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{"ociRepo": nil}),
	)

	_, err := types.Collect(newService(gqlClient).IterGrants(t.Context(), "no-such-repo", ocirepos.ListGrantsInput{}))
	if !errors.Is(err, gql.ErrNotFound) {
		t.Errorf("err = %v, want gql.ErrNotFound", err)
	}
}

func TestListGrantsPage(t *testing.T) {
	gqlClient := gqltest.NewClient(
		gqltest.RespondWithData(map[string]any{
			"ociRepo": map[string]any{
				"id": "aws-rds",
				"grants": map[string]any{
					"cursor": map[string]any{"next": "cursor-page-2"},
					"items": []map[string]any{
						{"id": "g-1", "action": "repo:pull", "recipientConditions": "*"},
					},
				},
			},
		}),
	)

	page, err := newService(gqlClient).ListGrantsPage(t.Context(), "aws-rds", ocirepos.ListGrantsInput{})
	if err != nil {
		t.Fatalf("ListGrantsPage: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("got %d grants, want 1", len(page.Items))
	}
	if page.Next != "cursor-page-2" {
		t.Errorf("Next = %q, want cursor-page-2", page.Next)
	}
	// Zero-valued input must omit the cursor variable entirely.
	if cursor := gqlClient.Requests()[0].Variables["cursor"]; cursor != nil {
		t.Errorf("cursor variable = %v, want nil (omitted)", cursor)
	}
}
