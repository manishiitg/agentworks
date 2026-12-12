package server

import (
	"context"
	"encoding/base64"
	"errors"
	"path"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
)

// The company's page look (#7189) is one company skill, page-look, that only administrators
// set. The dashboard list hands it to every agent before it makes a page, so no project has to
// install it. Without it, pages keep the AgentWorks look.
const (
	dashboardPageLookMaxText = 8 << 10
	dashboardPageLookMaxLogo = 32 << 10
)

var dashboardPageLookLogoTypes = map[string]string{".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp"}

func dashboardPageLook(ctx context.Context, workspacePath string) map[string]any {
	actor := companySkillActor(ctx)
	if strings.TrimSpace(actor.UserID) == "" {
		return nil
	}
	pkg, err := fetchCompanySkillPackage(ctx, actor, workspacePath, companyskills.PageLookSlug)
	if err != nil || pkg == nil {
		var ce *companyskills.Error
		reason := "not_set"
		if err != nil && !(errors.As(err, &ce) && ce.Code == "NOT_FOUND") {
			reason = "unavailable"
		}
		logOnChange("dashboard_page_look|"+actor.UserID+"|"+workspacePath, "[DASHBOARD] event=page_look person=%s workspace=%q found=false reason=%s", logUsernameForUserID(actor.UserID), workspacePath, reason)
		return nil
	}
	look := map[string]any{
		"skill":   companySkillSourcePrefix + companyskills.PageLookSlug,
		"version": pkg.DisplayVersion,
		"use":     "Use this look for every page you make or change: colours, font, logo, light or dark and the notes. A project's own page-look skill or the person's ask for one page wins for that page.",
	}
	logo := ""
	for _, file := range pkg.Files {
		name := strings.ToLower(file.Path)
		switch {
		case name == companyskills.SkillFile:
			text := file.Content
			if len(text) > dashboardPageLookMaxText {
				text = text[:dashboardPageLookMaxText]
			}
			look["text"] = text
		case logo == "" && strings.HasPrefix(name, "assets/logo."):
			mime := dashboardPageLookLogoTypes[path.Ext(name)]
			data := []byte(file.Content)
			if file.ContentBase64 != "" {
				decoded, err := base64.StdEncoding.DecodeString(file.ContentBase64)
				if err != nil {
					continue
				}
				data = decoded
			}
			if mime == "" || len(data) == 0 {
				continue
			}
			logo = file.Path
			if len(data) > dashboardPageLookMaxLogo {
				look["logo_note"] = "The company logo is too large to put in a page (32 KB at most). Ask an admin for a smaller one."
				continue
			}
			look["logo_data_url"] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
		}
	}
	logOnChange("dashboard_page_look|"+actor.UserID+"|"+workspacePath, "[DASHBOARD] event=page_look person=%s workspace=%q found=true version=%s logo=%q logo_embedded=%t", logUsernameForUserID(actor.UserID), workspacePath, pkg.DisplayVersion, logo, look["logo_data_url"] != nil)
	return look
}
