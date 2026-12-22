package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tranducanh3103/harness-agent/internal/vault"
)

const (
	backupListTimeout    = 35 * time.Second
	backupRestoreTimeout = 135 * time.Second
	maxDiscordReplyRunes = 1750
)

var (
	backupScriptPaths = map[string]string{
		"wavelink":  "/home/stephen/wavelink-audio-app/deploy/scripts/restore-db-gdrive.sh",
		"memostack": "/home/stephen/memostack/deploy/scripts/restore-mongo-gdrive.sh",
		"infra":     "/opt/harness-agent/scripts/restore-infra-gdrive.sh",
	}
	backupTargetLabels = map[string]string{
		"wavelink":  "WaveLink MySQL",
		"memostack": "MemoStack MongoDB",
		"infra":     "Homeserver Infra",
	}
	validBackupFileRegex = regexp.MustCompile(`^(latest|[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)?)$`)
	secretLeakRegex      = regexp.MustCompile(`AGE-SECRET-KEY-[A-Za-z0-9]+`)
)

type backupCmdRunner func(ctx context.Context, scriptPath string, args []string, stdinData string) (string, error)

func (s *Server) execBackupScript(ctx context.Context, scriptPath string, args []string, stdinData string) (string, error) {
	if s.backupRunner != nil {
		return s.backupRunner(ctx, scriptPath, args, stdinData)
	}
	cmdArgs := append([]string{"-n", "-H", "-u", "stephen", scriptPath}, args...)
	cmd := exec.CommandContext(ctx, "sudo", cmdArgs...)
	if stdinData != "" {
		cmd.Stdin = strings.NewReader(stdinData + "\n")
	}
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	err := cmd.Run()
	out := sanitizeBackupOutput(combined.String())
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, tailLines(out, 8))
	}
	return out, nil
}

func sanitizeBackupOutput(raw string) string {
	cleaned := secretLeakRegex.ReplaceAllString(raw, "[REDACTED-AGE-KEY]")
	return strings.TrimSpace(strings.ReplaceAll(cleaned, "\r\n", "\n"))
}

func normalizeBackupTier(tier string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(tier))
	if t == "" {
		return "daily", nil
	}
	switch t {
	case "daily", "weekly", "monthly":
		return t, nil
	default:
		return "", fmt.Errorf("tier không hợp lệ %q (chỉ chấp nhận daily, weekly, monthly)", tier)
	}
}

func validateBackupFileSpec(file string) (string, error) {
	f := strings.TrimSpace(file)
	if f == "" {
		return "latest", nil
	}
	if strings.Contains(f, "..") || strings.HasPrefix(f, "-") || strings.HasPrefix(f, "/") {
		return "", fmt.Errorf("tên file backup không hợp lệ: %q", file)
	}
	if !validBackupFileRegex.MatchString(f) {
		return "", fmt.Errorf("tên file backup chứa ký tự không được phép: %q", file)
	}
	return f, nil
}

func truncateRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max-3]) + "..."
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func (s *Server) handleBackupList(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target string `json:"target"`
		Tier   string `json:"tier"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}

	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target == "" {
		target = "all"
	}
	tier, err := normalizeBackupTier(in.Tier)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	var targets []string
	if target == "all" {
		targets = []string{"wavelink", "memostack", "infra"}
	} else if _, ok := backupScriptPaths[target]; ok {
		targets = []string{target}
	} else {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("target không hợp lệ %q (wavelink, memostack, infra, all)", in.Target))
		return
	}

	hasKey, _ := s.vault.HasBackupAgeKey()
	keyBadge := "Chưa lưu khóa giải mã Age trong Vault (bấm nút Lưu khóa giải mã hoặc nhập trực tiếp khi khôi phục)"
	if hasKey {
		keyBadge = "Đã lưu khóa giải mã Age an toàn trong Vault"
	}

	ctx, cancel := context.WithTimeout(r.Context(), backupListTimeout)
	defer cancel()

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Danh sách Sao lưu Google Drive (%s)\n", tier))
	sb.WriteString(fmt.Sprintf("Khóa giải mã: %s\n", keyBadge))

	type backupTargetEntry struct {
		Target string   `json:"target"`
		Label  string   `json:"label"`
		Files  []string `json:"files,omitempty"`
		Error  string   `json:"error,omitempty"`
	}
	items := make([]backupTargetEntry, 0, len(targets))
	anyErr := false
	for _, t := range targets {
		script := backupScriptPaths[t]
		out, runErr := s.execBackupScript(ctx, script, []string{"--list", tier}, "")
		sb.WriteString(fmt.Sprintf("\n**%s**\n", backupTargetLabels[t]))
		if runErr != nil {
			anyErr = true
			errStr := truncateRunes(runErr.Error(), 300)
			sb.WriteString(fmt.Sprintf("```\nLỗi liệt kê: %s\n```\n", errStr))
			items = append(items, backupTargetEntry{
				Target: t,
				Label:  backupTargetLabels[t],
				Error:  errStr,
			})
			continue
		}
		lines := filterNonHeaderLines(out, 5)
		items = append(items, backupTargetEntry{
			Target: t,
			Label:  backupTargetLabels[t],
			Files:  lines,
		})
		if len(lines) == 0 {
			sb.WriteString("_(trống)_\n")
		} else {
			sb.WriteString("```\n" + strings.Join(lines, "\n") + "\n```\n")
		}
	}

	writeJSONOK(w, map[string]any{
		"ok":                    !anyErr,
		"target":                target,
		"tier":                  tier,
		"backup_key_configured": hasKey,
		"items":                 items,
		"message":               truncateRunes(sb.String(), maxDiscordReplyRunes),
	})
}

func filterNonHeaderLines(out string, maxLines int) []string {
	var filtered []string
	for _, line := range strings.Split(out, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "===") {
			continue
		}
		filtered = append(filtered, tr)
		if len(filtered) >= maxLines {
			break
		}
	}
	return filtered
}

func (s *Server) handleBackupSetKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID        string `json:"user_id"`
		PIN           string `json:"pin"`
		AgePrivateKey string `json:"age_private_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	uid := strings.TrimSpace(in.UserID)
	if uid == "" {
		uid = "owner"
	}
	if _, err := vault.ExtractAgeSecretKey(in.AgePrivateKey); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.vault.VerifyFreshSensitivePIN(uid, in.PIN, "backup_set_key"); err != nil {
		s.recordBackupAudit(r.Context(), "backup_set_key_denied", uid, err.Error())
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err := s.vault.SetBackupAgeKey(in.AgePrivateKey); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.recordBackupAudit(r.Context(), "backup_key_updated", uid, "ok")
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"message": "Đã lưu khóa giải mã Age an toàn vào Vault. Từ nay bạn có thể khôi phục sao lưu bằng mã OTP Gmail mà không cần dán lại khóa.",
	})
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID        string `json:"user_id"`
		Target        string `json:"target"`
		Tier          string `json:"tier"`
		File          string `json:"file"`
		Mode          string `json:"mode"`
		OTPCode       string `json:"otp_code"`
		Confirm       string `json:"confirm"`
		AgePrivateKey string `json:"age_private_key"`
		Drop          bool   `json:"drop"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}

	target := strings.ToLower(strings.TrimSpace(in.Target))
	scriptPath, ok := backupScriptPaths[target]
	if !ok {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("target không hợp lệ %q (chỉ chấp nhận wavelink, memostack, infra)", in.Target))
		return
	}

	tier, err := normalizeBackupTier(in.Tier)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	fileSpec, err := validateBackupFileSpec(in.File)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "verify_only"
	}
	if mode != "restore" && mode != "verify_only" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("mode không hợp lệ %q (chỉ chấp nhận restore hoặc verify_only)", in.Mode))
		return
	}

	confirmUpper := strings.ToUpper(strings.TrimSpace(in.Confirm))
	if mode == "restore" && confirmUpper != "RESTORE" {
		writeJSONError(w, http.StatusBadRequest, "Để khôi phục dữ liệu thật, bạn phải nhập chính xác chữ `RESTORE` vào ô xác nhận.")
		return
	}
	if mode == "verify_only" && confirmUpper != "VERIFY" && confirmUpper != "RESTORE" {
		writeJSONError(w, http.StatusBadRequest, "Để kiểm tra giải mã, hãy nhập `VERIFY` hoặc `RESTORE` vào ô xác nhận.")
		return
	}

	// Resolve decryption key before consuming single-use OTP so missing-key errors don't burn OTP.
	var ageKey string
	if strings.TrimSpace(in.AgePrivateKey) != "" {
		ageKey, err = vault.ExtractAgeSecretKey(in.AgePrivateKey)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		ageKey, err = s.vault.GetBackupAgeKey()
		if err != nil {
			if errors.Is(err, vault.ErrVaultNotFound) {
				writeJSONError(w, http.StatusBadRequest, "Chưa có khóa giải mã Age trong Vault. Hãy bấm nút Lưu khóa giải mã hoặc dán khóa Age trực tiếp vào biểu mẫu.")
				return
			}
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	if _, err := s.vault.VerifyOTPChallenge("", "restore_backup", in.OTPCode); err != nil {
		s.recordBackupAudit(r.Context(), "backup_restore_otp_denied", target, err.Error())
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}

	args := []string{"--from-gdrive", fileSpec, "--tier", tier, "--key-stdin"}
	if mode == "verify_only" {
		args = append(args, "--verify-only")
	} else if target == "memostack" && in.Drop {
		args = append(args, "--drop")
	}

	ctx, cancel := context.WithTimeout(r.Context(), backupRestoreTimeout)
	defer cancel()

	out, runErr := s.execBackupScript(ctx, scriptPath, args, ageKey)
	if runErr != nil {
		s.recordBackupAudit(r.Context(), "backup_restore_failed", fmt.Sprintf("%s/%s/%s (%s)", target, tier, fileSpec, mode), runErr.Error())
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("Thực thi backup script `%s` thất bại: %s", target, truncateRunes(runErr.Error(), 600)))
		return
	}

	s.recordBackupAudit(r.Context(), "backup_restore_ok", fmt.Sprintf("%s/%s/%s (%s)", target, tier, fileSpec, mode), "ok")
	actionLabel := "Kiểm tra giải mã an toàn (verify-only)"
	if mode == "restore" {
		actionLabel = "Khôi phục dữ liệu từ Google Drive"
	}
	msg := fmt.Sprintf("**%s — %s** (`%s/%s`)\n```\n%s\n```", actionLabel, backupTargetLabels[target], tier, fileSpec, truncateRunes(tailLines(out, 14), 1400))
	writeJSONOK(w, map[string]any{
		"ok":      true,
		"target":  target,
		"tier":    tier,
		"file":    fileSpec,
		"mode":    mode,
		"message": truncateRunes(msg, maxDiscordReplyRunes),
	})
}

func (s *Server) recordBackupAudit(ctx context.Context, action, target, detail string) {
	if s.store == nil {
		return
	}
	_, _ = s.store.AddDailyObservation(ctx, time.Now().Format("2006-01-02"), "security", fmt.Sprintf("[%s] target=%s detail=%s", action, target, truncateRunes(detail, 240)))
}
