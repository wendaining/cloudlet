package workerpublish

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/artifacts"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"github.com/wendaining/cloudlet/internal/workers"
)

func TestDeploymentManifestRoundTrip(t *testing.T) {
	const module = `export default { fetch() { return new Response("ok") } };`
	prepared, err := workers.PrepareModuleWithFlagsAndEnvironment(
		[]byte(module), "2026-10-12", []string{"nodejs_compat"},
		map[string]string{"Z": "last", "A": "first", "TOKEN": "secret-value"},
	)
	if err != nil {
		t.Fatal(err)
	}
	moduleDigest := digestBytes(prepared.Module)
	configDigest := digestBytes(prepared.Config)
	secretVersionID := uuid.New()
	namespaces := []durableobjects.Namespace{{
		ID: uuid.New(), ClassName: "Store", Bindings: []string{"STORE", "BACKUP"},
	}}
	_, encoded, err := buildDeploymentManifest(prepared, moduleDigest, configDigest, []database.WorkerDeploymentSecret{{Name: "TOKEN", SecretVersionID: secretVersionID}}, namespaces)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := decodeDeploymentManifest(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != deploymentManifestVersion || manifest.ModuleDigest != moduleDigest || manifest.ConfigDigest != configDigest {
		t.Fatalf("decoded manifest = %+v", manifest)
	}
	if len(manifest.Environment) != 3 || manifest.Environment[0].Name != "A" || manifest.Environment[1].Name != "TOKEN" || manifest.Environment[2].Name != "Z" {
		t.Fatalf("manifest environment = %+v", manifest.Environment)
	}
	if manifest.Environment[0].SecretVersionID != "" || manifest.Environment[1].SecretVersionID != secretVersionID.String() {
		t.Fatalf("manifest secret markers = %+v", manifest.Environment)
	}
	if manifest.Environment[0].ValueDigest != digestBytes([]byte("first")) || manifest.Environment[2].ValueDigest != digestBytes([]byte("last")) {
		t.Fatalf("manifest value digests = %+v", manifest.Environment)
	}
	if len(manifest.DurableObjects) != 1 || manifest.DurableObjects[0].NamespaceID != namespaces[0].ID.String() || len(manifest.DurableObjects[0].Bindings) != 2 {
		t.Fatalf("manifest Durable Objects = %+v", manifest.DurableObjects)
	}
	deployment := database.WorkerDeployment{
		ID: uuid.New(), ArtifactDigest: moduleDigest, ConfigDigest: configDigest,
		Entry: prepared.Entry, CompatibilityDate: prepared.CompatibilityDate,
		CompatibilityFlags: prepared.CompatibilityFlags,
	}
	if err := validateManifestForDeployment(manifest, deployment); err != nil {
		t.Fatalf("matching deployment rejected: %v", err)
	}
	for name, change := range map[string]func(*database.WorkerDeployment){
		"module digest": func(value *database.WorkerDeployment) { value.ArtifactDigest = digestBytes([]byte("other")) },
		"config digest": func(value *database.WorkerDeployment) { value.ConfigDigest = digestBytes([]byte("other")) },
		"entry":         func(value *database.WorkerDeployment) { value.Entry = "other.mjs" },
		"date":          func(value *database.WorkerDeployment) { value.CompatibilityDate = "2026-10-13" },
		"flags":         func(value *database.WorkerDeployment) { value.CompatibilityFlags = nil },
	} {
		t.Run(name, func(t *testing.T) {
			changed := deployment
			change(&changed)
			if err := validateManifestForDeployment(manifest, changed); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validation error = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestDeploymentManifestRejectsInvalidContents(t *testing.T) {
	valid := deploymentManifest{
		Version:            deploymentManifestVersion,
		ModuleDigest:       digestBytes([]byte("module")),
		ConfigDigest:       digestBytes([]byte("config")),
		Entry:              "index.mjs",
		CompatibilityDate:  "2026-10-12",
		CompatibilityFlags: []string{},
		Environment: []deploymentManifestEnvironment{{
			Name: "MESSAGE", ValueDigest: digestBytes([]byte("hello")),
		}},
	}
	tests := map[string]func(*deploymentManifest){
		"version":           func(value *deploymentManifest) { value.Version = 2 },
		"module digest":     func(value *deploymentManifest) { value.ModuleDigest = "invalid" },
		"config digest":     func(value *deploymentManifest) { value.ConfigDigest = strings.ToUpper(value.ConfigDigest) },
		"missing entry":     func(value *deploymentManifest) { value.Entry = "" },
		"invalid env name":  func(value *deploymentManifest) { value.Environment[0].Name = "1INVALID" },
		"duplicate env":     func(value *deploymentManifest) { value.Environment = append(value.Environment, value.Environment[0]) },
		"invalid env hash":  func(value *deploymentManifest) { value.Environment[0].ValueDigest = "bad" },
		"invalid secret id": func(value *deploymentManifest) { value.Environment[0].SecretVersionID = "not-a-uuid" },
		"invalid object": func(value *deploymentManifest) {
			value.DurableObjects = []deploymentManifestObject{{NamespaceID: uuid.Nil.String(), ClassName: "Store", Bindings: []string{"STORE"}}}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := valid
			manifest.Environment = append([]deploymentManifestEnvironment(nil), valid.Environment...)
			change(&manifest)
			encoded, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := decodeDeploymentManifest(encoded); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("decode error = %v, want fs.ErrInvalid", err)
			}
		})
	}
	for name, encoded := range map[string]string{
		"malformed":     "{",
		"unknown field": `{"version":1,"unknown":true}`,
		"trailing":      `{"version":1}{}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeDeploymentManifest([]byte(encoded)); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
}

func TestBuildDeploymentManifestRejectsUnboundSecret(t *testing.T) {
	prepared, err := workers.PrepareModuleWithFlagsAndEnvironment(
		[]byte(`export default { fetch() { return new Response("ok") } };`), "2026-10-12", nil,
		map[string]string{"MESSAGE": "hello"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := buildDeploymentManifest(
		prepared, digestBytes(prepared.Module), digestBytes(prepared.Config),
		[]database.WorkerDeploymentSecret{{Name: "TOKEN", SecretVersionID: uuid.New()}}, nil,
	); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("missing prepared secret returned %v, want fs.ErrInvalid", err)
	}
}

func TestReadVerifiedArtifact(t *testing.T) {
	directory := t.TempDir()
	store, err := artifacts.New(directory, 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	service := &Service{artifacts: store}
	digest, err := store.Put(strings.NewReader("worker content"))
	if err != nil {
		t.Fatal(err)
	}
	content, err := service.readVerifiedArtifact("module", digest, 64)
	if err != nil || string(content) != "worker content" {
		t.Fatalf("verified content = %q (%v)", content, err)
	}
	if _, err := service.readVerifiedArtifact("module", digest, 4); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("size limit error = %v, want fs.ErrInvalid", err)
	}
	path := filepath.Join(directory, digest)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered value"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.readVerifiedArtifact("module", digest, 64); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("tampered artifact error = %v, want fs.ErrInvalid", err)
	}
}

func TestRestoreRequestValidation(t *testing.T) {
	projectID, deploymentID := uuid.New(), uuid.New()
	if err := validateRestoreRequest(projectID, deploymentID, "restore-1"); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	tests := map[string]struct {
		project    uuid.UUID
		deployment uuid.UUID
		key        string
	}{
		"missing project":    {deployment: deploymentID, key: "restore"},
		"missing deployment": {project: projectID, key: "restore"},
		"blank key":          {project: projectID, deployment: deploymentID, key: " \t"},
		"long key":           {project: projectID, deployment: deploymentID, key: strings.Repeat("k", 257)},
		"NUL key":            {project: projectID, deployment: deploymentID, key: "restore\x00"},
		"invalid UTF-8 key":  {project: projectID, deployment: deploymentID, key: "\xff"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := validateRestoreRequest(test.project, test.deployment, test.key); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("validation error = %v, want fs.ErrInvalid", err)
			}
		})
	}
}
