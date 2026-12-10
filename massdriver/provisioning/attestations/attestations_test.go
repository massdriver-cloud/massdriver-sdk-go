package attestations_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/config"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/client"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/provisioning/attestations"
)

// fakeRegistry serves one subject manifest per repo at `latest`, unless
// subject is nil, and records the blobs and manifests pushed to it.
type fakeRegistry struct {
	mu        sync.Mutex
	subject   []byte
	blobs     map[string][]byte
	manifests map[string][]byte // "<repo>@<digest>" -> manifest
	auth      []string
	// noDigestHeader leaves out Docker-Content-Digest, which registries need
	// not send.
	noDigestHeader bool
}

func newFakeRegistry(t *testing.T) (*fakeRegistry, *httptest.Server) {
	t.Helper()
	f := &fakeRegistry{
		subject:   []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","artifactType":"application/vnd.massdriver.deployment-step.v1+json"}`),
		blobs:     map[string][]byte{},
		manifests: map[string][]byte{},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeRegistry) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	p := strings.TrimPrefix(r.URL.Path, "/v2/")
	switch {
	case strings.HasSuffix(p, "/manifests/latest") && f.subject != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		if !f.noDigestHeader {
			w.Header().Set("Docker-Content-Digest", digest.FromBytes(f.subject).String())
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(f.subject)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(f.subject)
		}
	case strings.Contains(p, "/blobs/uploads/") && r.Method == http.MethodPost:
		w.Header().Set("Location", r.URL.Path+"session")
		w.WriteHeader(http.StatusAccepted)
	case strings.Contains(p, "/blobs/uploads/") && r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.blobs[r.URL.Query().Get("digest")] = body
		w.WriteHeader(http.StatusCreated)
	case strings.Contains(p, "/manifests/") && r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		repo, ref, _ := strings.Cut(p, "/manifests/")
		f.manifests[repo+"@"+ref] = body
		if !f.noDigestHeader {
			w.Header().Set("Docker-Content-Digest", digest.FromBytes(body).String())
		}
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newService(url string) *attestations.Service {
	return attestations.NewService(&client.Client{Config: config.Config{
		OrganizationID: "acme",
		URL:            url,
		Credentials:    config.Credentials{AuthHeaderValue: "Basic ZGVwOnRvaw=="},
	}}, "7f3c9a2e-5b1d-4c8e-9a0f-2d6e8b4c1a37")
}

func TestPush_StepRepo(t *testing.T) {
	reg, srv := newFakeRegistry(t)
	statement := []byte(`{"_type":"https://in-toto.io/Statement/v1","predicateType":"https://massdriver.cloud/attestations/inventory/v1"}`)

	desc, err := newService(srv.URL).Push(t.Context(), attestations.PushInput{
		Step:        "src",
		MediaType:   attestations.MediaTypeInToto,
		Content:     statement,
		Annotations: map[string]string{"org.opencontainers.image.created": "2026-12-01T00:00:00Z"},
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if desc.ArtifactType != attestations.MediaTypeInToto {
		t.Errorf("ArtifactType = %q, want %q", desc.ArtifactType, attestations.MediaTypeInToto)
	}

	if len(reg.manifests) != 1 {
		t.Fatalf("pushed %d manifests, want only the attestation: %v", len(reg.manifests), keys(reg.manifests))
	}
	raw, ok := reg.manifests["acme/7f3c9a2e-5b1d-4c8e-9a0f-2d6e8b4c1a37/src@"+desc.Digest.String()]
	if !ok {
		t.Fatalf("manifest not pushed by digest to the step repo; pushed: %v", keys(reg.manifests))
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if m.Subject == nil || m.Subject.Digest != digest.FromBytes(reg.subject) {
		t.Errorf("subject = %+v, want the latest manifest's digest", m.Subject)
	}
	if len(m.Layers) != 1 || m.Layers[0].MediaType != attestations.MediaTypeInToto || m.Layers[0].Digest != digest.FromBytes(statement) {
		t.Errorf("layers = %+v, want the one statement layer", m.Layers)
	}
	if string(reg.blobs[digest.FromBytes(statement).String()]) != string(statement) {
		t.Error("statement blob not pushed")
	}
	if m.Annotations["org.opencontainers.image.created"] != "2026-12-01T00:00:00Z" {
		t.Errorf("annotations = %v", m.Annotations)
	}
	for _, a := range reg.auth {
		if a != "Basic ZGVwOnRvaw==" {
			t.Errorf("Authorization = %q, want the deployment's basic auth", a)
		}
	}
}

func TestPush_NoDigestHeader(t *testing.T) {
	reg, srv := newFakeRegistry(t)
	reg.noDigestHeader = true

	desc, err := newService(srv.URL).Push(t.Context(), attestations.PushInput{
		Step:      "src",
		MediaType: attestations.MediaTypeInToto,
		Content:   []byte(`{"_type":"https://in-toto.io/Statement/v1"}`),
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(reg.manifests["acme/7f3c9a2e-5b1d-4c8e-9a0f-2d6e8b4c1a37/src@"+desc.Digest.String()], &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if m.Subject == nil || m.Subject.Digest != digest.FromBytes(reg.subject) || m.Subject.Size != int64(len(reg.subject)) {
		t.Errorf("subject = %+v, want the latest manifest's digest and size", m.Subject)
	}
}

func TestSubject(t *testing.T) {
	for name, noDigestHeader := range map[string]bool{"digest header": false, "no digest header": true} {
		t.Run(name, func(t *testing.T) {
			reg, srv := newFakeRegistry(t)
			reg.noDigestHeader = noDigestHeader
			desc, err := newService(srv.URL).Subject(t.Context(), "src")
			if err != nil {
				t.Fatalf("Subject: %v", err)
			}
			if desc.Digest != digest.FromBytes(reg.subject) || desc.MediaType != ocispec.MediaTypeImageManifest {
				t.Errorf("Subject = %+v, want the latest manifest", desc)
			}
		})
	}
}

func TestPush_DeploymentRepo(t *testing.T) {
	reg, srv := newFakeRegistry(t)

	desc, err := newService(srv.URL).Push(t.Context(), attestations.PushInput{
		MediaType: attestations.MediaTypeDSSE,
		Content:   []byte(`{"payloadType":"application/vnd.in-toto+json","payload":"e30=","signatures":[]}`),
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if len(reg.manifests) != 1 {
		t.Fatalf("pushed %d manifests, want only the attestation: %v", len(reg.manifests), keys(reg.manifests))
	}
	if _, ok := reg.manifests["acme/7f3c9a2e-5b1d-4c8e-9a0f-2d6e8b4c1a37@"+desc.Digest.String()]; !ok {
		t.Fatalf("manifest not pushed to the deployment repo; pushed: %v", keys(reg.manifests))
	}
}

func TestPush_SameAttestation(t *testing.T) {
	reg, srv := newFakeRegistry(t)
	svc := newService(srv.URL)
	input := attestations.PushInput{
		Step:        "src",
		MediaType:   attestations.MediaTypeInToto,
		Content:     []byte(`{"_type":"https://in-toto.io/Statement/v1"}`),
		Annotations: map[string]string{"org.opencontainers.image.created": "2026-12-01T00:00:00Z"},
	}
	first, err := svc.Push(t.Context(), input)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	second, err := svc.Push(t.Context(), input)
	if err != nil {
		t.Fatalf("Push again: %v", err)
	}
	if first.Digest != second.Digest || len(reg.manifests) != 1 {
		t.Errorf("pushed %v and %v as %d manifests, want one", first.Digest, second.Digest, len(reg.manifests))
	}
}

func TestPush_NoSubject(t *testing.T) {
	reg, srv := newFakeRegistry(t)
	reg.subject = nil
	_, err := newService(srv.URL).Push(t.Context(), attestations.PushInput{
		Step:      "src",
		MediaType: attestations.MediaTypeInToto,
		Content:   []byte(`{}`),
	})
	if err == nil || !strings.Contains(err.Error(), "resolve attestation subject") {
		t.Fatalf("Push = %v, want an error resolving the subject", err)
	}
	if len(reg.manifests) != 0 {
		t.Errorf("pushed %v, want nothing", keys(reg.manifests))
	}
}

func TestPush_Invalid(t *testing.T) {
	_, srv := newFakeRegistry(t)
	svc := newService(srv.URL)
	tests := []struct {
		name  string
		input attestations.PushInput
	}{
		{"unknown media type", attestations.PushInput{MediaType: "application/json", Content: []byte(`{}`)}},
		{"no content", attestations.PushInput{MediaType: attestations.MediaTypeInToto}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Push(t.Context(), tc.input); err == nil {
				t.Error("Push succeeded, want an error")
			}
		})
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
