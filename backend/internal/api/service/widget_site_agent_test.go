package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/askie/grix/backend/internal/model"
	"github.com/askie/grix/backend/internal/store"
	"github.com/redis/go-redis/v9"
)

const siteAgentOwner int64 = 7801

func optionalAgent(id int64) OptionalStringUpdate {
	raw := fmt.Sprintf("%d", id)
	return OptionalStringUpdate{Set: true, Value: &raw}
}

// setupWidgetSiteAgentTest 预置账号默认（text=1/voice=2）与站点备选（text=11/voice=12）agent。
func setupWidgetSiteAgentTest(t *testing.T) {
	t.Helper()
	tdb := setupWidgetSiteServiceTest(t)
	mr := miniredis.RunT(t)
	store.RDB = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = store.RDB.Close()
		store.RDB = nil
		tdb.Close()
	})
	seed := func(id, owner int64, provider int16) {
		if err := store.DB.Create(&model.Agent{
			ID: id, OwnerID: owner, AgentName: fmt.Sprint(id), Status: 1, ProviderType: provider,
			VoiceProvider: "p", VoiceModel: "m", VoiceAPIKeyCipher: "c", VoiceAllowVisitor: true,
		}).Error; err != nil {
			t.Fatalf("seed agent: %v", err)
		}
	}
	seed(1, siteAgentOwner, model.AgentProviderAPI)
	seed(2, siteAgentOwner, model.AgentProviderVoice)
	seed(11, siteAgentOwner, model.AgentProviderAPI)
	seed(12, siteAgentOwner, model.AgentProviderVoice)
	seed(21, 9999, model.AgentProviderAPI) // 他人的 agent
	if err := store.DB.Create(&model.UserSetting{
		UserID: siteAgentOwner, AutoDelegateAgentID: ptrInt64(1), VoiceAutoDelegateAgentID: ptrInt64(2),
	}).Error; err != nil {
		t.Fatalf("seed setting: %v", err)
	}
}

func createAgentSite(t *testing.T, text, voice OptionalStringUpdate) WidgetSiteDTO {
	t.Helper()
	resp, err := WidgetSiteCreate(WidgetSiteCreateInput{
		OwnerUserID: siteAgentOwner, SiteName: "S", AllowedOrigins: []string{"https://s.example.com"},
		TextAgentID: text, VoiceAgentID: voice,
	})
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	return resp.Site
}

func initAgentVisitor(t *testing.T, site WidgetSiteDTO, key string) *WidgetVisitorInitResp {
	t.Helper()
	resp, err := WidgetVisitorInit(WidgetVisitorInitInput{
		SiteKey: site.SiteKey, VisitorKey: key, PageURL: "https://s.example.com/",
		Origin: "https://s.example.com", WSURL: "wss://api.example.com/ws",
	})
	if err != nil {
		t.Fatalf("visitor init: %v", err)
	}
	return resp
}

func boundTextAgent(sessionID string) int64 {
	id, _ := store.RDB.HGet(context.Background(), fmt.Sprintf("im:delegate:%s:%d", sessionID, siteAgentOwner), "agent_id").Int64()
	return id
}

func updateAgentSite(site WidgetSiteDTO, text, voice OptionalStringUpdate) (*WidgetSiteDTO, error) {
	return WidgetSiteUpdate(WidgetSiteUpdateInput{
		OwnerUserID: siteAgentOwner, SiteID: site.ID, SiteName: "Renamed",
		Status: model.WidgetSiteStatusActive, TextAgentID: text, VoiceAgentID: voice,
	})
}

func TestWidgetSiteAgents_RoutePerSiteWithAccountFallback(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	custom := initAgentVisitor(t, createAgentSite(t, optionalAgent(11), optionalAgent(12)), "vk_a")
	plain := initAgentVisitor(t, createAgentSite(t, OptionalStringUpdate{}, OptionalStringUpdate{}), "vk_b")

	for _, tc := range []struct {
		session     string
		text, voice int64
	}{{custom.SessionID, 11, 12}, {plain.SessionID, 1, 2}} {
		if got := boundTextAgent(tc.session); got != tc.text {
			t.Fatalf("text agent = %d, want %d", got, tc.text)
		}
		if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, tc.session); !ok || got != tc.voice {
			t.Fatalf("voice agent = %d,%v want %d", got, ok, tc.voice)
		}
	}
	if !custom.VoiceEnabled {
		t.Fatal("voice should be enabled for site voice agent")
	}
	// 非访客会话仍走账号默认
	if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, "ordinary"); !ok || got != 2 {
		t.Fatalf("ordinary session voice = %d,%v", got, ok)
	}
}

func TestWidgetSiteAgents_SessionChoiceWinsAndOldSessionKeepsTextAgent(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, OptionalStringUpdate{}, OptionalStringUpdate{})
	first := initAgentVisitor(t, site, "vk_a")
	if _, err := updateAgentSite(site, optionalAgent(11), optionalAgent(12)); err != nil {
		t.Fatalf("update: %v", err)
	}
	again := initAgentVisitor(t, site, "vk_a")
	if again.SessionID != first.SessionID || boundTextAgent(first.SessionID) != 1 {
		t.Fatalf("existing session must keep its text agent, got %d", boundTextAgent(first.SessionID))
	}
	if got := boundTextAgent(initAgentVisitor(t, site, "vk_new").SessionID); got != 11 {
		t.Fatalf("new session text agent = %d, want 11", got)
	}
	if got, _ := ResolveSessionVoiceAgentID(siteAgentOwner, first.SessionID); got != 12 {
		t.Fatalf("voice must follow site immediately, got %d", got)
	}
	store.RDB.HSet(context.Background(), VoiceDelegateKey(first.SessionID, siteAgentOwner), "agent_id", 2)
	if got, _ := ResolveSessionVoiceAgentID(siteAgentOwner, first.SessionID); got != 2 {
		t.Fatalf("session voice choice must win, got %d", got)
	}
}

func TestWidgetSiteAgents_UnavailableDoesNotFallBack(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, optionalAgent(11), optionalAgent(12))
	store.DB.Model(&model.Agent{}).Where("id IN ?", []int64{11, 12}).Update("status", 3)

	visitor := initAgentVisitor(t, site, "vk_a")
	if got := boundTextAgent(visitor.SessionID); got != 0 {
		t.Fatalf("must not bind a text agent, got %d", got)
	}
	if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, visitor.SessionID); ok || visitor.VoiceEnabled {
		t.Fatalf("voice must be unavailable, got %d enabled=%v", got, visitor.VoiceEnabled)
	}
	// 失效的 agent 不挡其他字段编辑，并对外标记失效
	dto, err := updateAgentSite(site, optionalAgent(11), optionalAgent(12))
	if err != nil {
		t.Fatalf("editing other fields must work: %v", err)
	}
	if dto.SiteName != "Renamed" || !dto.TextAgentUnavailable || !dto.VoiceAgentUnavailable {
		t.Fatalf("unexpected dto: %+v", dto)
	}
}

func TestWidgetSiteAgents_SharedAgentRevoked(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	if err := store.DB.Create(&model.User{ID: siteAgentOwner, Username: "site-owner", Status: 1}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	now := time.Now()
	if err := store.DB.Create(&model.AgentShare{
		ID: 1, AgentID: 21, OwnerID: 9999, SharedTo: siteAgentOwner,
		Status: model.AgentShareStatusActive, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed share: %v", err)
	}
	site := createAgentSite(t, optionalAgent(21), OptionalStringUpdate{})
	if got := boundTextAgent(initAgentVisitor(t, site, "vk_a").SessionID); got != 21 {
		t.Fatalf("shared agent not bound, got %d", got)
	}
	store.DB.Model(&model.AgentShare{}).Where("id = 1").Update("status", model.AgentShareStatusRevoked)
	if got := boundTextAgent(initAgentVisitor(t, site, "vk_b").SessionID); got != 0 {
		t.Fatalf("revoked agent must not be bound, got %d", got)
	}
}

func TestWidgetSiteAgents_UpdateSemantics(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, optionalAgent(11), optionalAgent(12))

	// 旧客户端不携带字段：保留
	dto, err := updateAgentSite(site, OptionalStringUpdate{}, OptionalStringUpdate{})
	if err != nil || dto.TextAgentID == nil || *dto.TextAgentID != 11 || dto.VoiceAgentID == nil || *dto.VoiceAgentID != 12 {
		t.Fatalf("omitted fields must be kept: %+v err=%v", dto, err)
	}
	for name, in := range map[string][2]OptionalStringUpdate{
		"voice agent as text": {optionalAgent(12), {}},
		"text agent as voice": {{}, optionalAgent(11)},
		"foreign agent":       {optionalAgent(21), {}},
		"missing agent":       {optionalAgent(404), {}},
	} {
		if _, err := updateAgentSite(site, in[0], in[1]); !errors.Is(err, ErrWidgetSiteAgentInvalid) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	blank := ""
	clear := OptionalStringUpdate{Set: true, Value: &blank}
	if _, err := updateAgentSite(site, clear, clear); err != nil {
		t.Fatalf("clear: %v", err)
	}
	detail, err := WidgetSiteDetail(siteAgentOwner, site.ID)
	if err != nil || detail.TextAgentID != nil || detail.VoiceAgentID != nil {
		t.Fatalf("fields must be cleared: %+v err=%v", detail, err)
	}
}

func TestWidgetSiteAgents_VoiceOffDoesNotInheritAccountDefault(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, OptionalStringUpdate{}, optionalAgent(0))
	if site.VoiceAgentID == nil || *site.VoiceAgentID != 0 || site.VoiceAgentUnavailable {
		t.Fatalf("voice off must be explicit and not flagged: %+v", site)
	}
	visitor := initAgentVisitor(t, site, "vk_a")
	if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, visitor.SessionID); ok || visitor.VoiceEnabled {
		t.Fatalf("voice must be off, got %d enabled=%v", got, visitor.VoiceEnabled)
	}
	if got := boundTextAgent(visitor.SessionID); got != 1 {
		t.Fatalf("text agent = %d, want account default", got)
	}
	// 未携带保留，空串恢复跟随默认
	dto, err := updateAgentSite(site, OptionalStringUpdate{}, OptionalStringUpdate{})
	if err != nil || dto.VoiceAgentID == nil || *dto.VoiceAgentID != 0 {
		t.Fatalf("omitted voice must stay off: %+v err=%v", dto, err)
	}
	blank := ""
	if _, err := updateAgentSite(site, OptionalStringUpdate{}, OptionalStringUpdate{Set: true, Value: &blank}); err != nil {
		t.Fatalf("follow default: %v", err)
	}
	if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, visitor.SessionID); !ok || got != 2 {
		t.Fatalf("voice = %d,%v want account default", got, ok)
	}
}

func TestWidgetSiteAgents_TextOffDoesNotInheritAccountDefault(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, optionalAgent(0), OptionalStringUpdate{})
	if site.TextAgentID == nil || *site.TextAgentID != 0 || site.TextAgentUnavailable {
		t.Fatalf("text off must be explicit and not flagged: %+v", site)
	}
	first := initAgentVisitor(t, site, "vk_a")
	if got := boundTextAgent(first.SessionID); got != 0 {
		t.Fatalf("text agent = %d, want none", got)
	}
	if WidgetTextAgentActive(siteAgentOwner, first.SessionID) {
		t.Fatal("visitor must be told a human is replying")
	}
	if got, ok := ResolveSessionVoiceAgentID(siteAgentOwner, first.SessionID); !ok || got != 2 {
		t.Fatalf("voice = %d,%v want account default", got, ok)
	}

	// 未携带保留不设置
	dto, err := updateAgentSite(site, OptionalStringUpdate{}, OptionalStringUpdate{})
	if err != nil || dto.TextAgentID == nil || *dto.TextAgentID != 0 {
		t.Fatalf("omitted text must stay off: %+v err=%v", dto, err)
	}
	// 空串恢复跟随默认，对新访客生效
	blank := ""
	follow := OptionalStringUpdate{Set: true, Value: &blank}
	if _, err := updateAgentSite(site, follow, OptionalStringUpdate{}); err != nil {
		t.Fatalf("follow default: %v", err)
	}
	second := initAgentVisitor(t, site, "vk_b")
	if got := boundTextAgent(second.SessionID); got != 1 || !WidgetTextAgentActive(siteAgentOwner, second.SessionID) {
		t.Fatalf("text agent = %d, want active account default", got)
	}
	// 账号没有默认文字 agent 时仍可保存，由人工接待
	store.DB.Model(&model.UserSetting{}).Where("user_id = ?", siteAgentOwner).Update("auto_delegate_agent_id", nil)
	if _, err := updateAgentSite(site, follow, OptionalStringUpdate{}); err != nil {
		t.Fatalf("missing default must not block saving: %v", err)
	}
	if got := boundTextAgent(initAgentVisitor(t, site, "vk_c").SessionID); got != 0 {
		t.Fatalf("text agent = %d, want none", got)
	}
}

// owner 切换为人工后，访客刷新页面不能把 agent 绑回来；重新开启后恢复。
func TestWidgetSiteAgents_OwnerTakeoverSurvivesVisitorReload(t *testing.T) {
	setupWidgetSiteAgentTest(t)
	site := createAgentSite(t, optionalAgent(11), OptionalStringUpdate{})
	visitor := initAgentVisitor(t, site, "vk_a")
	if got := boundTextAgent(visitor.SessionID); got != 11 {
		t.Fatalf("text agent = %d, want 11", got)
	}

	key := fmt.Sprintf("im:delegate:%s:%d", visitor.SessionID, siteAgentOwner)
	store.RDB.Del(context.Background(), key)
	store.DB.Create(&model.DelegationLog{SessionID: visitor.SessionID, UserID: siteAgentOwner, AgentID: 11, Action: "stop"})
	again := initAgentVisitor(t, site, visitor.VisitorKey)
	if again.SessionID != visitor.SessionID {
		t.Fatal("visitor must keep the session")
	}
	if got := boundTextAgent(visitor.SessionID); got != 0 {
		t.Fatalf("text agent = %d, takeover must survive reload", got)
	}

	store.DB.Create(&model.DelegationLog{SessionID: visitor.SessionID, UserID: siteAgentOwner, AgentID: 11, Action: "start"})
	initAgentVisitor(t, site, visitor.VisitorKey)
	if got := boundTextAgent(visitor.SessionID); got != 11 {
		t.Fatalf("text agent = %d, want 11 after owner restarts", got)
	}
}
