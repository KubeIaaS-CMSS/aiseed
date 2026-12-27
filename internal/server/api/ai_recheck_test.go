package api

import (
	"context"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/aihelper"
	"aiseed.ai/aiseed/internal/server/store"
)

type changeDuringTool struct {
	*fakeAI
	change func()
}

func (f *changeDuringTool) ToolEnv(reader aihelper.APIReader) aihelper.ToolEnv {
	f.change()
	return f.fakeAI.ToolEnv(reader)
}

func (f *changeDuringTool) Ask(context.Context, aihelper.AskRequest) (aihelper.Result, error) {
	f.change()
	return aihelper.Result{Answer: "old-tenant-answer"}, nil
}

func TestMCPRechecksAuthorizationBeforeReturningToolOutput(t *testing.T) {
	for _, boundary := range []string{"disabled", "membership"} {
		t.Run(boundary, func(t *testing.T) {
			ai := &changeDuringTool{fakeAI: &fakeAI{available: true}}
			rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
			defer rig.st.Close()
			read := rig.mint("read")
			if err := rig.st.SetSetting(store.SettingMCPEnabled, "true"); err != nil {
				t.Fatal(err)
			}
			ran := false
			ai.change = func() {
				ran = true
				if boundary == "disabled" {
					if err := rig.st.SetSetting(store.SettingMCPEnabled, "false"); err != nil {
						t.Fatal(err)
					}
				} else {
					bumpAssistantMembership(t, rig)
				}
			}
			reply := rig.rpc(read, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_api","arguments":{"query":"mcp status"}}}`)
			result := reply["result"].(map[string]any)
			content := result["content"].([]any)[0].(map[string]any)
			if !ran || result["isError"] != true || strings.Contains(content["text"].(string), "/api/v1/") {
				t.Fatalf("revoked result: %v", result)
			}
		})
	}
}

func bumpAssistantMembership(t *testing.T, rig *tokenRig) {
	t.Helper()
	var member store.TenantMembership
	if err := rig.st.DB().Where("tenant_id = ?", requestTestTenantID(t, rig.st)).First(&member).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Model(&member).Update("version", member.Version+1).Error; err != nil {
		t.Fatal(err)
	}
}

func TestAIRechecksMembershipBeforeReturningAnswer(t *testing.T) {
	ai := &changeDuringTool{fakeAI: &fakeAI{available: true}}
	rig := newTokenRig(t, func(d *Deps) { d.AI = ai })
	defer rig.st.Close()
	ran := false
	ai.change = func() { ran = true; bumpAssistantMembership(t, rig) }
	rec := rig.do(rig.session, "POST", "/api/v1/ai/ask", `{"task":"ask","question":"hello"}`)
	if !ran || rec.Code != 401 || strings.Contains(rec.Body.String(), "old-tenant-answer") {
		t.Fatalf("revoked reply: %d %s", rec.Code, rec.Body)
	}
}
