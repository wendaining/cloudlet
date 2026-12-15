package workerpublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
	"github.com/wendaining/cloudlet/internal/durableobjects"
	"github.com/wendaining/cloudlet/internal/workers"
)

const (
	deploymentManifestVersion  = 1
	maxDeploymentManifestBytes = 1 << 20
)

type deploymentManifest struct {
	Version            int                             `json:"version"`
	ModuleDigest       string                          `json:"module_digest"`
	ConfigDigest       string                          `json:"config_digest"`
	Entry              string                          `json:"entry"`
	CompatibilityDate  string                          `json:"compatibility_date"`
	CompatibilityFlags []string                        `json:"compatibility_flags"`
	Environment        []deploymentManifestEnvironment `json:"environment,omitempty"`
	DurableObjects     []deploymentManifestObject      `json:"durable_objects,omitempty"`
}

type deploymentManifestEnvironment struct {
	Name            string `json:"name"`
	ValueDigest     string `json:"value_digest"`
	SecretVersionID string `json:"secret_version_id,omitempty"`
}

type deploymentManifestObject struct {
	NamespaceID string   `json:"namespace_id"`
	ClassName   string   `json:"class_name"`
	Bindings    []string `json:"bindings"`
}

func buildDeploymentManifest(prepared workers.RuntimeConfig, moduleDigest, configDigest string, secretRefs []database.WorkerDeploymentSecret, namespaces []durableobjects.Namespace) (deploymentManifest, []byte, error) {
	secrets := make(map[string]uuid.UUID, len(secretRefs))
	for _, binding := range secretRefs {
		if _, exists := secrets[binding.Name]; exists {
			return deploymentManifest{}, nil, fmt.Errorf("duplicate Worker secret binding %q: %w", binding.Name, fs.ErrInvalid)
		}
		if binding.SecretVersionID == uuid.Nil {
			return deploymentManifest{}, nil, fmt.Errorf("Worker secret binding %q has an empty version: %w", binding.Name, fs.ErrInvalid)
		}
		secrets[binding.Name] = binding.SecretVersionID
	}

	environment := make([]deploymentManifestEnvironment, 0, len(prepared.Environment))
	for _, binding := range prepared.Environment {
		valueDigest := digestBytes([]byte(binding.Value))
		entry := deploymentManifestEnvironment{Name: binding.Name, ValueDigest: valueDigest}
		if versionID, ok := secrets[binding.Name]; ok {
			entry.SecretVersionID = versionID.String()
			delete(secrets, binding.Name)
		}
		environment = append(environment, entry)
	}
	if len(secrets) != 0 {
		for name := range secrets {
			return deploymentManifest{}, nil, fmt.Errorf("Worker secret binding %q has no prepared runtime value: %w", name, fs.ErrInvalid)
		}
	}

	objects := make([]deploymentManifestObject, 0, len(namespaces))
	for _, namespace := range namespaces {
		objects = append(objects, deploymentManifestObject{
			NamespaceID: namespace.ID.String(),
			ClassName:   namespace.ClassName,
			Bindings:    append([]string(nil), namespace.Bindings...),
		})
	}
	manifest := deploymentManifest{
		Version:            deploymentManifestVersion,
		ModuleDigest:       moduleDigest,
		ConfigDigest:       configDigest,
		Entry:              prepared.Entry,
		CompatibilityDate:  prepared.CompatibilityDate,
		CompatibilityFlags: append([]string{}, prepared.CompatibilityFlags...),
		Environment:        environment,
		DurableObjects:     objects,
	}
	if err := validateDeploymentManifest(manifest); err != nil {
		return deploymentManifest{}, nil, err
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return deploymentManifest{}, nil, fmt.Errorf("encode Worker deployment manifest: %w", err)
	}
	return manifest, encoded, nil
}

func decodeDeploymentManifest(encoded []byte) (deploymentManifest, error) {
	var manifest deploymentManifest
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return deploymentManifest{}, fmt.Errorf("decode Worker deployment manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return deploymentManifest{}, fmt.Errorf("decode Worker deployment manifest: trailing JSON value: %w", fs.ErrInvalid)
	}
	if err := validateDeploymentManifest(manifest); err != nil {
		return deploymentManifest{}, err
	}
	return manifest, nil
}

func validateDeploymentManifest(manifest deploymentManifest) error {
	if manifest.Version != deploymentManifestVersion {
		return fmt.Errorf("unsupported Worker deployment manifest version %d: %w", manifest.Version, fs.ErrInvalid)
	}
	for name, digest := range map[string]string{"module": manifest.ModuleDigest, "config": manifest.ConfigDigest} {
		if !validDigest(digest) {
			return fmt.Errorf("invalid Worker %s digest %q in deployment manifest: %w", name, digest, fs.ErrInvalid)
		}
	}
	if manifest.Entry == "" {
		return fmt.Errorf("Worker deployment manifest is missing its entry: %w", fs.ErrInvalid)
	}
	seen := make(map[string]struct{}, len(manifest.Environment))
	for _, binding := range manifest.Environment {
		if !workers.ValidEnvironmentName(binding.Name) {
			return fmt.Errorf("invalid Worker environment binding name %q in deployment manifest: %w", binding.Name, fs.ErrInvalid)
		}
		if _, exists := seen[binding.Name]; exists {
			return fmt.Errorf("duplicate Worker environment binding %q in deployment manifest: %w", binding.Name, fs.ErrInvalid)
		}
		seen[binding.Name] = struct{}{}
		if !validDigest(binding.ValueDigest) {
			return fmt.Errorf("invalid Worker environment binding digest for %q: %w", binding.Name, fs.ErrInvalid)
		}
		if binding.SecretVersionID != "" {
			versionID, err := uuid.Parse(binding.SecretVersionID)
			if err != nil || versionID == uuid.Nil {
				return fmt.Errorf("invalid Worker secret version for binding %q: %w", binding.Name, fs.ErrInvalid)
			}
		}
	}
	for _, object := range manifest.DurableObjects {
		namespaceID, err := uuid.Parse(object.NamespaceID)
		if err != nil || namespaceID == uuid.Nil || object.ClassName == "" || len(object.Bindings) == 0 {
			return fmt.Errorf("invalid Durable Object binding in Worker deployment manifest: %w", fs.ErrInvalid)
		}
	}
	return nil
}

func validateManifestForDeployment(manifest deploymentManifest, deployment database.WorkerDeployment) error {
	if manifest.ModuleDigest != deployment.ArtifactDigest || manifest.ConfigDigest != deployment.ConfigDigest {
		return fmt.Errorf("Worker deployment manifest digests do not match deployment %s: %w", deployment.ID, fs.ErrInvalid)
	}
	if manifest.Entry != deployment.Entry || manifest.CompatibilityDate != deployment.CompatibilityDate {
		return fmt.Errorf("Worker deployment manifest entry or compatibility date does not match deployment %s: %w", deployment.ID, fs.ErrInvalid)
	}
	if !slices.Equal(normalizeFlags(manifest.CompatibilityFlags), normalizeFlags(deployment.CompatibilityFlags)) {
		return fmt.Errorf("Worker deployment manifest compatibility flags do not match deployment %s: %w", deployment.ID, fs.ErrInvalid)
	}
	return nil
}

func normalizeFlags(flags []string) []string {
	if flags == nil {
		return []string{}
	}
	return flags
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	for _, character := range value {
		if !(character >= '0' && character <= '9') && !(character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

func (s *Service) readVerifiedArtifact(kind, digest string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("read Worker %s artifact %s: positive size limit required: %w", kind, digest, fs.ErrInvalid)
	}
	file, err := s.artifacts.Open(digest)
	if err != nil {
		return nil, fmt.Errorf("read Worker %s artifact %s: %w", kind, digest, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Worker %s artifact %s: %w", kind, digest, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("Worker %s artifact %s exceeds %d bytes: %w", kind, digest, maxBytes, fs.ErrInvalid)
	}
	actual := digestBytes(data)
	if actual != digest {
		return nil, fmt.Errorf("Worker %s artifact %s has digest %s: %w", kind, digest, actual, fs.ErrInvalid)
	}
	return data, nil
}
