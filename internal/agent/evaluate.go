package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

type trialInput struct {
	taskID uuid.UUID
	digest string
}

// Evaluate intentionally keeps the expected text out of the Codex prompt.
// Each variant is a separate ordinary run with a separate Git working tree.
func Evaluate(ctx context.Context, api *client.Client, project, caseID string, log io.Writer) (apigen.WorkEvaluation, error) {
	var empty apigen.WorkEvaluation
	if api == nil || log == nil {
		return empty, errors.New("evaluation requires an API client and log output")
	}
	if err := api.CheckAgentEndpoint(); err != nil {
		return empty, err
	}
	e, err := api.GetWorkEvaluation(ctx, project, caseID)
	if err != nil {
		return empty, err
	}
	if e.ProjectId.String() != project || e.Id.String() != caseID {
		return empty, errors.New("unexpected comparison identity")
	}
	pending, err := pendingTrials(e)
	if err != nil || len(pending) == 0 {
		return e, err
	}
	source, err := api.EvaluationInput(ctx, e)
	if err != nil {
		return empty, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(source)) != e.InitialDigest {
		return empty, errors.New("source page does not match recorded digest")
	}
	for _, trial := range pending {
		if err := runTrial(ctx, api, project, source, trial, log); err != nil {
			return empty, fmt.Errorf("%s: %w", trial.Variant, err)
		}
	}
	return api.GetWorkEvaluation(ctx, project, caseID)
}

func pendingTrials(e apigen.WorkEvaluation) ([]apigen.WorkTrial, error) {
	if len(e.Trials) != 2 || e.Trials[0].TaskId == e.Trials[1].TaskId {
		return nil, errors.New("two distinct trial tasks are required")
	}
	var pending []apigen.WorkTrial
	for i, variant := range []string{"baseline", "corrected"} {
		t := e.Trials[i]
		if t.TaskId == uuid.Nil || t.Variant != variant || t.Agent != "evaluation-"+e.Id.String()+"-"+variant {
			return nil, fmt.Errorf("invalid %s trial definition", variant)
		}
		switch t.State {
		case "queued":
			pending = append(pending, t)
		case "cancelled", "interrupted", "failed", "succeeded":
			// Never replace completed or interrupted history on a second invocation.
		default:
			return nil, fmt.Errorf("trial %s is %s", t.TaskId, t.State)
		}
	}
	return pending, nil
}

func runTrial(ctx context.Context, api *client.Client, project string, source []byte, trial apigen.WorkTrial, log io.Writer) (err error) {
	dir, err := os.MkdirTemp("", "cloudlet-comparison-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := command(ctx, dir, []string{"git", "init", "--quiet"}).Run(); err != nil {
		return fmt.Errorf("prepare trial workspace: %w", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "public"), 0700); err != nil {
		return err
	}
	index := filepath.Join(dir, "public", "index.html")
	if err := os.WriteFile(index, source, 0600); err != nil {
		return err
	}
	initial, err := os.ReadFile(index)
	if err != nil {
		return err
	}
	if sha256.Sum256(initial) != sha256.Sum256(source) {
		return errors.New("trial workspace differs from source")
	}
	cfg := Config{
		ProjectID: project, Agent: trial.Agent, Directory: dir, Sandbox: "workspace-write",
		Once: true, Turns: 3, Poll: time.Second, Timeout: 15 * time.Minute, Verify: []string{"cat", "public/index.html"},
		trial: &trialInput{taskID: trial.TaskId, digest: fmt.Sprintf("%x", sha256.Sum256(initial))},
	}
	return Watch(ctx, api, cfg, log)
}

func (r *runner) uploadTrial(ctx context.Context, c apigen.WorkClaim, proof *apigen.WorkVerification) error {
	zipData, hash, err := archiveIndex(r.programs.directory, "public", "")
	if err != nil {
		return err
	}
	if proof.Sha256 != hash {
		return errors.New("trial output changed during verification")
	}
	project := r.cfg.ProjectID
	artifact, err := r.api.UploadPreview(ctx, project, "trial-"+c.Run.TaskId.String(), zipData)
	if err != nil {
		return err
	}
	if artifact.ArtifactDigest != fmt.Sprintf("%x", sha256.Sum256(zipData)) {
		return errors.New("trial archive digest mismatch")
	}
	resource, err := r.api.AttachWorkResource(ctx, project, c.Run.TaskId.String(), apigen.AttachWorkResourceRequest{Kind: "file", Reference: artifact.Id.String(), Reason: "保留对照评测的实际输出"})
	if err != nil {
		return err
	}
	proof.InitialDigest = &r.cfg.trial.digest
	proof.OutputResourceId = &resource.Id
	return nil
}
