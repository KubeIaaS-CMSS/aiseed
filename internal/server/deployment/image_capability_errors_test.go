package deployment

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/accelerator"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/planning"
)

func TestUnreadableImageCapabilitiesRemainAnInternalFailure(t *testing.T) {
	for _, action := range []string{"evaluate", "create"} {
		for _, quota := range []float64{0, 20} {
			t.Run(action+map[bool]string{true: " with quota", false: " without quota"}[quota > 0], func(t *testing.T) {
				s, req := dgpuPreflightRig(t, action, 1, "vllm", "vllm/vllm-openai:latest", `["--max-model-len","4096"]`, accelerator.VendorNVIDIA)
				want := errors.New("injected catalog read outage")
				req.VRAMLimitGiB = quota
				if err := s.d.Store.DB().Callback().Query().Before("gorm:query").Register("fail_image_reads", func(tx *gorm.DB) {
					if tx.Statement.Table == "image_versions" {
						tx.AddError(want)
					}
				}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.d.Store.DB().Callback().Query().Remove("fail_image_reads") })
				var err error
				if action == "evaluate" {
					_, err = s.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: req})
				} else {
					_, err = s.Create(t.Context(), req)
				}
				if !errors.Is(err, want) || KindOf(err) != KindInternal {
					t.Fatalf("catalog outage must remain internal: kind=%v err=%v", KindOf(err), err)
				}
			})
		}
	}
}

func TestCatalogReadFailureCannotBecomeAFieldError(t *testing.T) {
	want := errors.New("catalog unavailable")
	failure := &planning.ImageCatalogReadError{Err: want}
	for _, err := range []error{failure, invalid(failure), conflict(failure)} {
		errs := &evaluateFieldErrors{}
		if !errs.add("placement", err) || errs.empty() {
			t.Fatal("failure was lost")
		}
		out := &evaluation{}
		out.fieldErrors(&dto.EvaluateResponse{}, errs)
		if KindOf(out.err) != KindInternal || !errors.Is(out.err, want) || len(out.resp.Errors) != 0 {
			t.Fatalf("catalog outage became a validation response: %+v err=%v", out.resp, out.err)
		}
	}
}

func TestCatalogReadFailureDoesNotBecomeStalePlacement(t *testing.T) {
	s, req := dgpuPreflightRig(t, "revalidate", 1, "vllm", "vllm/vllm-openai:latest", `["--max-model-len","4096"]`, accelerator.VendorNVIDIA)
	// resolveImage fills this before the real revalidation call.
	req.Image = "vllm/vllm-openai:latest"
	node, err := s.d.Store.NodeByUUID(req.NodeUUID)
	if err != nil {
		t.Fatal(err)
	}
	model, err := s.d.Store.GetModel(req.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("catalog read failed during revalidation")
	if err := s.d.Store.DB().Callback().Query().Before("gorm:query").Register("fail_revalidation_image", func(tx *gorm.DB) {
		if tx.Statement.Table == "image_versions" {
			tx.AddError(want)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.d.Store.DB().Callback().Query().Remove("fail_revalidation_image") })
	engine, err := deploy.SelectEngine("vllm")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.revalidateAutomaticPlacement(t.Context(), &req, engine, model, templateSelection{}, planning.Placement{}, deploy.LaunchConfig{}, nil, "served", node, "/models", nil, deploy.ContainerOverrides{}, 0)
	if !errors.Is(err, want) || KindOf(err) != KindInternal {
		t.Fatalf("read failure became stale placement: kind=%v err=%v", KindOf(err), err)
	}
}
