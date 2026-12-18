package web

import (
	"net/http"
	"strings"

	"github.com/ivangsm/corvo/internal/apperr"
)

func (h *Handler) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	if sess, ok := h.currentSession(r); ok {
		if h.revalidateSession(r.Context(), sess) {
			redirectSeeOther(w, "/panel")
			return
		}
		h.sessions.delete(sess.ID)
		h.tokenResults.deleteSession(sess.ID)
		h.clearSessionCookie(w, r)
	}
	if h.deps.Identity == nil {
		h.renderUnavailable(w, r, nil, "Identity")
		return
	}
	h.renderLogin(w, r, http.StatusOK, "")
}

func (h *Handler) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	if h.deps.Identity == nil {
		h.renderUnavailable(w, r, nil, "Identity")
		return
	}
	if err := parsePostForm(w, r); err != nil {
		h.renderLogin(w, r, http.StatusBadRequest, "The sign-in form could not be read.")
		return
	}
	token := strings.TrimSpace(r.PostFormValue("token"))
	if token == "" {
		h.renderLogin(w, r, http.StatusUnauthorized, "Invalid API token.")
		return
	}
	auth, err := h.deps.Identity.AuthenticateToken(r.Context(), token)
	if err != nil {
		if apperr.IsCode(err, apperr.CodeUnauthenticated) {
			h.renderLogin(w, r, http.StatusUnauthorized, "Invalid API token.")
			return
		}
		h.renderErr(w, r, nil, err)
		return
	}
	csrf, err := randomHex(32)
	if err != nil {
		h.renderError(w, r, nil, http.StatusInternalServerError, "Internal Server Error", "Unable to start a session.")
		return
	}
	oldSessionID := ""
	if oldCookie, cookieErr := r.Cookie(sessionCookieName); cookieErr == nil && oldCookie.Value != "" {
		oldSessionID = oldCookie.Value
	}
	sess, err := h.sessions.create(auth, csrf, h.now(), h.sessionTTL())
	if err != nil {
		h.renderError(w, r, nil, http.StatusInternalServerError, "Internal Server Error", "Unable to start a session.")
		return
	}
	if oldSessionID != "" {
		h.sessions.delete(oldSessionID)
		h.tokenResults.deleteSession(oldSessionID)
	}
	h.setSessionCookie(w, r, sess.ID)
	redirectSeeOther(w, "/panel")
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess, ok := h.requireSession(w, r)
	if !ok {
		return
	}
	if !h.checkCSRF(w, r, sess) {
		return
	}
	h.sessions.delete(sess.ID)
	h.tokenResults.deleteSession(sess.ID)
	h.clearSessionCookie(w, r)
	redirectSeeOther(w, "/login")
}
