package deployment

import (
	"encoding/json"
	"maps"
	"slices"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/chipmatch"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
)

func (r *evaluateState) chatTemplateKwargsControls() (*dto.ChatTemplateKwargsControls, bool) {
	engine := r.eng.Name()
	if engine != deploy.EngineVLLM && engine != deploy.EngineSGLang {
		return nil, false
	}
	selection := r.selection
	modelResolved := r.model != nil
	if r.model == nil && r.req.ModelID != 0 {
		// Field errors can stop evaluation before template model resolution.
		model, err := r.s.d.Store.GetModel(r.req.ModelID)
		if err == nil {
			applyCurrentModelAPIContract(&selection, model)
			modelResolved = true
		}
	}
	if !declaresChatOperation(selection.APIContract) {
		return nil, modelResolved
	}
	return &dto.ChatTemplateKwargsControls{
		ThinkingKeys:           []string{"enable_thinking"},
		ReasoningEffortOptions: []string{"low", "medium", "high"},
	}, modelResolved
}

func declaresChatOperation(raw json.RawMessage) bool {
	var contract inferenceapi.Contract
	if json.Unmarshal(raw, &contract) != nil {
		return false
	}
	operation, ok := contract.CheckOperation()
	return ok && operation.Type == inferenceapi.OperationChat
}

// ProjectCloneChatTemplateArgs prepares the saved value for a fresh deploy
// form. A hidden field uses the custom arguments, just as in an edit.
func (s *Service) ProjectCloneChatTemplateArgs(req *dto.DeployRequest) {
	key := deploy.ChatTemplateKwargsKey
	kwargs, _ := req.QuickParams[key].(string)
	if kwargs == "" || req.ContainerOverrides["command_mode"] == string(deploy.CommandManual) {
		return
	}
	engine, err := deploy.SelectEngine(req.Engine)
	if err != nil || (engine.Name() != deploy.EngineVLLM && engine.Name() != deploy.EngineSGLang) {
		return
	}
	selection := templateSelection{}
	if req.TemplateID != 0 {
		// Resolve the declared contract without resolving runtime assets,
		// weights or placement. An unresolved spec can still keep the value
		// in the custom arguments while the user selects a valid spec.
		if template, err := s.d.Store.InferenceModelByID(req.TemplateID); err == nil {
			spec, _, err := selectInferenceSpec(*template, req.TemplateSpecSource, req.TemplateSpecName, chipmatch.GPU{}, req.Engine, req.Scenario)
			if err == nil {
				selection.Spec = spec
				selection.APIContract, _ = EffectiveTemplateAPIContract(*template, *spec)
			}
		}
	}
	if model, err := s.d.Store.GetModel(req.ModelID); err == nil {
		applyCurrentModelAPIContract(&selection, model)
	}
	if declaresChatOperation(selection.APIContract) {
		return
	}
	args, err := deploy.ParseArgsText(req.ExtraArgs)
	if err == nil {
		req.ExtraArgs = deploy.FormatArgsText(deploy.WithChatTemplateArg(engine.Name(), args, kwargs))
		delete(req.QuickParams, key)
	}
}

// Clear a draft for an unavailable field before validation. A saved value
// can still be edited through the custom arguments.
func (r *evaluateState) clearHiddenChatTemplateDraft() bool {
	engine := r.eng.Name()
	if r.resp.ChatTemplateKwargs != nil || (engine != deploy.EngineVLLM && engine != deploy.EngineSGLang) ||
		r.req.ContainerOverrides["command_mode"] == string(deploy.CommandManual) {
		return false
	}
	key := deploy.ChatTemplateKwargsKey
	value, stated := r.req.QuickParams[key]
	if !stated {
		return false
	}
	if r.base != nil && r.base.Quick.DefaultChatTemplateKwargs != "" {
		edited, _, err := deploy.EditedParams(r.eng.Name(), r.base.Quick, map[string]any{key: value}, nil)
		if err == nil && len(edited) == 0 {
			return false
		}
	}
	r.req.QuickParams = maps.Clone(r.req.QuickParams)
	delete(r.req.QuickParams, key)
	if r.base != nil {
		r.base.Quick.DefaultChatTemplateKwargs = ""
	}
	// Field errors can stop evaluation before the full form projection.
	r.resp.FormValues = map[string]any{key: nil}
	return true
}

func (r *evaluateState) launchFormValues(submittedExtra []string, clearHiddenDraft bool) (map[string]any, []deploy.MovedFlag) {
	values := launchConfigMap(r.quick)
	args := r.launch.UserResidual
	moved := r.launch.Moved
	key := deploy.ChatTemplateKwargsKey
	index := slices.IndexFunc(moved, func(entry deploy.MovedFlag) bool { return entry.Key == key })
	if r.resp.ChatTemplateKwargs == nil {
		delete(values, key)
		_, explicit := r.req.QuickParams[key]
		stored := r.base != nil && r.base.Quick.DefaultChatTemplateKwargs != ""
		kwargs := r.quick.DefaultChatTemplateKwargs
		showInArgs := kwargs != "" && (index >= 0 || explicit || stored)
		clearHiddenDraft = clearHiddenDraft || (showInArgs && (explicit || (stored && index < 0)))
		if clearHiddenDraft && r.base != nil {
			args, moved = submittedExtra, nil
		}
		if showInArgs {
			args = deploy.WithChatTemplateArg(r.eng.Name(), args, kwargs)
			if index >= 0 && moved != nil {
				moved = slices.Delete(slices.Clone(moved), index, index+1)
			}
		}
	} else if r.base != nil && index >= 0 {
		// An edit only applies the chat-template backfill. Keep other user
		// arguments in the text box so none are lost on the next evaluation.
		args = deploy.ArgsWithoutChatTemplate(r.eng.Name(), submittedExtra)
		moved = moved[index : index+1]
	}
	if clearHiddenDraft {
		values[key] = nil
	}
	values["extra_args"] = deploy.FormatArgsText(args)
	return values, moved
}
