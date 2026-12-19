package webhook

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/tranducanh3103/harness-agent/internal/mcpeco"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"
)

func (lp *LinkPortal) renderWatchTrial(w http.ResponseWriter, sid, label string) {
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		http.Error(w, "Đã kết nối. Không tạo được phiên thử.", 500)
		return
	}
	nonce := hex.EncodeToString(buf[:])
	lp.mu.Lock()
	if e := lp.googleOAuths[sid]; e != nil {
		e.LikeNonce = nonce
	}
	lp.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	renderGooglePortalHTML(w, 200, "Đã kết nối YouTube", fmt.Sprintf(`<p>Kênh <strong>%s</strong> đã được cấp quyền đọc và ghi. Bạn có thể đóng trang này.</p>
 <form method="post" action="/oauth/google/watch-like">
 <input type="hidden" name="sid" value="%s"><input type="hidden" name="nonce" value="%s">
 <label for="video">Thử một video (tuỳ chọn). Nhập ID YouTube gồm 11 ký tự.</label>
 <input id="video" name="video" required maxlength="11" pattern="[A-Za-z0-9_-]{11}">
 <p>Nút này sẽ ghi một lượt thích thật nếu YouTube trả về none. Video đã thích hoặc không thích sẽ được giữ nguyên.</p>
 <button type="submit">Thích một video trên YouTube</button></form>`, html.EscapeString(label), html.EscapeString(sid), nonce))
}

func (lp *LinkPortal) handleWatchLike(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	id := strings.TrimSpace(r.PostFormValue("video"))
	if !regexp.MustCompile("^[a-zA-Z0-9_-]{11}$").MatchString(id) {
		http.Error(w, "ID video không hợp lệ", 400)
		return
	}
	lp.mu.Lock()
	e := lp.googleOAuths[r.PostFormValue("sid")]
	if e == nil || e.YouTubeAuth == nil || !e.Completed || e.WatchChannel == "" || e.LikeNonce == "" || e.LikeNonce != r.PostFormValue("nonce") || time.Now().After(e.ExpiresAt) {
		lp.mu.Unlock()
		http.Error(w, "Phiên thử đã dùng hoặc hết hạn.", 403)
		return
	}
	e.LikeNonce = ""
	channel := e.WatchChannel
	lp.mu.Unlock()
	auth, err := lp.server.vault.GetYouTubeAccount(channel)
	if err != nil {
		http.Error(w, "Không đọc được tài khoản YouTube.", 500)
		return
	}
	result, err := mcpeco.NewYouTubeClient(nil).WithAccount(auth).TrySingleLike(r.Context(), channel, id)
	if err != nil {
		renderGooglePortalHTML(w, 502, "Chưa xác minh được lượt thích", html.EscapeString(err.Error()))
		return
	}
	renderGooglePortalHTML(w, 200, "Kết quả thử một video", fmt.Sprintf("<p>%s · %s</p>", id, html.EscapeString(result)))
}
