package agent

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

// Retain only the provider identity, never the draft credentials.
type draftSelection struct {
	id, kind, baseURL string
	models            []appport.RemoteModelInfo
}

func selectDraftModels(req *appport.ProviderUpsertRequest, models []appport.RemoteModelInfo) draftSelection {
	if req == nil {
		return draftSelection{}
	}
	return draftSelection{req.ID, req.Kind, req.BaseURL, models}
}

func (s draftSelection) forProvider(req appport.ProviderUpsertRequest) []appport.RemoteModelInfo {
	if req.ID != s.id || req.Kind != s.kind || req.BaseURL != s.baseURL {
		return nil
	}
	return s.models
}

// An async response is valid only for the form and values that requested it.
type formProbe struct {
	form   *kit.FormModal
	values map[string]string
}

func (q formProbe) stale(current *kit.FormModal) bool {
	if q.form == nil {
		return false
	}
	if current != q.form {
		return true
	}
	if !maps.Equal(q.values, current.Values()) {
		current.SetStatus("Form changed. Run the check again.", kit.ToneWarning)
		return true
	}
	return false
}

func (m *Model) buildDraftProviderRequest(res kit.FormResult) (appport.ProviderUpsertRequest, error) {
	timeoutSec := 0
	if rawTO := strings.TrimSpace(res.Values["timeout"]); rawTO != "" {
		n, err := strconv.Atoi(rawTO)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Timeout must be a non-negative integer")
		}
		timeoutSec = n
	}
	hdrs, err := parseHeaderPairs(res.Values["headers"])
	if err != nil {
		return appport.ProviderUpsertRequest{}, err
	}
	ctxWin := 0
	if rawCtx := strings.TrimSpace(res.Values["ctx_win"]); rawCtx != "" {
		n, err := strconv.Atoi(rawCtx)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Context Window must be a non-negative integer")
		}
		ctxWin = n
	}
	maxIn := 0
	if rawIn := strings.TrimSpace(res.Values["max_in"]); rawIn != "" {
		n, err := strconv.Atoi(rawIn)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Input Tokens must be a non-negative integer")
		}
		maxIn = n
	}
	if ctxWin > 0 && maxIn > ctxWin {
		return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Input Tokens (%d) cannot exceed Context Window (%d)", maxIn, ctxWin)
	}
	maxOut := 0
	if rawOut := strings.TrimSpace(res.Values["max_out"]); rawOut != "" {
		n, err := strconv.Atoi(rawOut)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Output Tokens must be a non-negative integer")
		}
		maxOut = n
	}
	return appport.ProviderUpsertRequest{
		ID:                strings.TrimSpace(res.Values["id"]),
		Name:              strings.TrimSpace(res.Values["name"]),
		Kind:              strings.TrimSpace(res.Values["kind"]),
		BaseURL:           strings.TrimSpace(res.Values["base_url"]),
		APIKeyEnv:         strings.TrimSpace(res.Values["api_key_env"]),
		APIKey:            strings.TrimSpace(res.Values["api_key"]),
		TimeoutSec:        timeoutSec,
		Headers:           hdrs,
		HeadersSet:        true,
		ContextWindow:     ctxWin,
		MaxInputTokens:    maxIn,
		MaxOutputTokens:   maxOut,
		AllowInsecureHTTP: res.Bools["insecure"],
		Disabled:          res.Bools["disabled"],
	}, nil
}

func (m *Model) finishAgentCfgForm(res kit.FormResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled {
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		m.cfgOverlay.draftModels = draftSelection{}
		return nil
	}
	fm := m.cfgOverlay.form
	kind := m.cfgOverlay.formKind

	if res.ActionID != "" {
		probe := formProbe{form: fm, values: res.Values}
		adv := m.cfgAdvPort()
		if adv == nil {
			if fm != nil {
				fm.SetStatus("Advanced agent config unavailable", kit.ToneWarning)
			}
			return nil
		}
		switch kind {
		case agentCfgFormProvider:
			draft, err := m.buildDraftProviderRequest(res)
			if err != nil {
				if fm != nil {
					fm.Error = err.Error()
				}
				return nil
			}
			if strings.TrimSpace(draft.BaseURL) == "" {
				if fm != nil {
					fm.Error = "Base URL is required before testing or fetching /models"
				}
				return nil
			}
			if fm != nil {
				fm.Error = ""
				if res.ActionID == "test" {
					fm.SetStatus("Testing connection…", kit.ToneInfo)
				} else {
					fm.SetStatus("Fetching /models…", kit.ToneInfo)
				}
			}
			draftCopy := draft
			testOnly := res.ActionID == "test"
			m.cfgOverlay.loading = true
			return func(c context.Context) uirt.Msg {
				out, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), appport.FetchModelsRequest{
					ProviderID: draftCopy.ID,
					Draft:      &draftCopy,
				})
				return agentCfgRemoteModelsMsg{probe: probe,
					res:          out,
					err:          err,
					testOnly:     testOnly,
					forFormDraft: true,
					draftReq:     &draftCopy,
				}
			}
		case agentCfgFormModel:
			if res.ActionID == "autodetect" {
				pid := strings.TrimSpace(res.Values["provider"])
				mid := strings.TrimSpace(res.Values["id"])
				if mid == "" {
					if fm != nil {
						fm.Error = "Enter a Model ID first"
					}
					return nil
				}
				if fm != nil {
					fm.Error = ""
					fm.SetStatus("Detecting limits for "+mid+"…", kit.ToneInfo)
				}
				m.cfgOverlay.loading = true
				return func(c context.Context) uirt.Msg {
					meta, err := adv.LookupModelMetadata(ensureCtx(c), appport.ModelMetadataLookupRequest{
						ProviderID: pid,
						ModelID:    mid,
					})
					return agentCfgModelMetaMsg{probe: probe, modelID: mid, meta: meta, err: err}
				}
			}
		}
		return nil
	}

	if !res.Submitted {
		return nil
	}
	switch kind {
	case agentCfgFormProvider:
		draft, err := m.buildDraftProviderRequest(res)
		if err != nil {
			if fm != nil {
				fm.Error = err.Error()
				if !fm.ShowAdvanced {
					low := strings.ToLower(err.Error())
					if strings.Contains(low, "timeout") || strings.Contains(low, "header") || strings.Contains(low, "context") || strings.Contains(low, "token") || strings.Contains(low, "max ") {
						fm.ShowAdvanced = true
					}
				}
			}
			return nil
		}
		var mids []string
		for _, part := range strings.Split(res.Values["models"], ",") {
			if p := strings.TrimSpace(part); p != "" {
				mids = append(mids, p)
			}
		}
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		pid := draft.ID
		isNew := true
		for _, existing := range m.cfgOverlay.snap.Providers {
			if strings.EqualFold(existing.ID, pid) {
				isNew = false
				break
			}
		}
		// Keep rich fetched metadata for any selected IDs still present in the models field.
		selected := m.cfgOverlay.draftModels.forProvider(draft)
		draftByID := make(map[string]appport.RemoteModelInfo, len(selected))
		for _, dm := range selected {
			draftByID[strings.ToLower(strings.TrimSpace(dm.ID))] = dm
		}
		var richModels []appport.RemoteModelInfo
		var plainIDs []string
		for _, mid := range mids {
			if dm, ok := draftByID[strings.ToLower(mid)]; ok {
				richModels = append(richModels, dm)
			} else {
				plainIDs = append(plainIDs, mid)
			}
		}
		if isNew && len(mids) == 0 {
			m.cfgOverlay.pendingPostProv = pid
		}
		draft.ModelIDs = plainIDs
		draft.Models = richModels
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		m.cfgOverlay.draftModels = draftSelection{}
		return m.upsertAgentProviderCmd("provider", draft)
	case agentCfgFormModel:
		ctxW := 0
		if ctxRaw := strings.TrimSpace(res.Values["ctx"]); ctxRaw != "" {
			n, err := strconv.Atoi(ctxRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Context Window must be a non-negative integer"
				}
				return nil
			}
			ctxW = n
		}
		maxIn := 0
		if inRaw := strings.TrimSpace(res.Values["max_in"]); inRaw != "" {
			n, err := strconv.Atoi(inRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Max Input Tokens must be a non-negative integer"
				}
				return nil
			}
			maxIn = n
		}
		if ctxW > 0 && maxIn > ctxW {
			if fm != nil {
				fm.Error = fmt.Sprintf("Max Input Tokens (%d) cannot exceed Context Window (%d)", maxIn, ctxW)
			}
			return nil
		}
		maxOut := 0
		if outRaw := strings.TrimSpace(res.Values["out"]); outRaw != "" {
			n, err := strconv.Atoi(outRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Max Output Tokens must be a non-negative integer"
				}
				return nil
			}
			maxOut = n
		}
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("model", appport.EcosystemMutationRequest{
			Op:              "upsert_model",
			Key:             strings.TrimSpace(res.Values["provider"]),
			Value:           strings.TrimSpace(res.Values["id"]),
			Secondary:       strings.TrimSpace(res.Values["name"]),
			Tertiary:        strings.TrimSpace(res.Values["think"]),
			ContextWindow:   ctxW,
			MaxInputTokens:  maxIn,
			MaxOutputTokens: maxOut,
			LimitsSet:       true,
			BoolVal:         res.Bools["disabled"],
		})
	case agentCfgFormAPIKey:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.upsertAgentProviderCmd("API key", appport.ProviderUpsertRequest{
			ID:        m.cfgOverlay.formProv,
			APIKey:    strings.TrimSpace(res.Values["api_key"]),
			MergeOnly: true,
		})
	case agentCfgFormMCP:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		envPairs, err := parseHeaderPairs(res.Values["env"])
		if err != nil {
			if fm != nil {
				fm.Error = "Env vars: " + err.Error()
			}
			return nil
		}
		hdrPairs, err := parseHeaderPairs(res.Values["headers"])
		if err != nil {
			if fm != nil {
				fm.Error = "Headers: " + err.Error()
			}
			return nil
		}
		toSec := 0
		if rawTO := strings.TrimSpace(res.Values["timeout"]); rawTO != "" {
			n, err := strconv.Atoi(rawTO)
			if err != nil || n < 0 || n > 300 {
				if fm != nil {
					fm.Error = "Timeout must be 0..300 seconds"
				}
				return nil
			}
			toSec = n
		}
		tr := strings.TrimSpace(res.Values["transport"])
		rawTarget := strings.TrimSpace(res.Values["target"])
		cmdOrURL := rawTarget
		var args []string
		if tr != "http" {
			if parts := textutil.ParseShellArgs(rawTarget); len(parts) > 0 {
				cmdOrURL = parts[0]
				args = parts[1:]
			}
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{
			Op:         "upsert_mcp",
			Key:        strings.TrimSpace(res.Values["id"]),
			Secondary:  tr,
			Value:      cmdOrURL,
			Args:       args,
			Env:        envPairs,
			EnvSet:     true,
			Headers:    hdrPairs,
			HeadersSet: true,
			IntVal:     toSec,
		})
	case agentCfgFormMCPSecret:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		secKey := strings.TrimSpace(res.Values["key"])
		secVal := strings.TrimSpace(res.Values["value"])
		if secKey == "" {
			if fm != nil {
				fm.Error = "Secret key is required"
			}
			return nil
		}
		st := m.cfgOverlay.mcpSecrets
		if st == nil {
			return nil
		}
		srvID := st.serverID
		srvSource := st.source
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		if secVal == "" {
			return m.mutateAgentEcoCmd("MCP secret", appport.EcosystemMutationRequest{
				Op:                 "delete_mcp_secret",
				Key:                srvID,
				Secondary:          secKey,
				Tertiary:           srvSource,
				ExpectedMCPBinding: st.bindingKey,
			})
		}
		return m.mutateAgentEcoCmd("MCP secret", appport.EcosystemMutationRequest{
			Op:                 "set_mcp_secret",
			Key:                srvID,
			Secondary:          secKey,
			Value:              secVal,
			Tertiary:           srvSource,
			ExpectedMCPBinding: st.bindingKey,
		})
	case agentCfgFormSafetyVal:
		return m.submitSafetyValueForm(res, ctx)
	case agentCfgFormSkillDir:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("skills dir", appport.EcosystemMutationRequest{
			Op:    "add_skills_dir",
			Value: strings.TrimSpace(res.Values["dir"]),
		})
	case agentCfgFormWebProvider:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("web provider", appport.EcosystemMutationRequest{
			Op:    "set_web",
			Key:   "search_provider",
			Value: strings.TrimSpace(res.Values["provider"]),
		})
	}
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	return nil
}
