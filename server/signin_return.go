package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Handing a sign-in back from the person's own browser, for Matty Plasma
// (from 4.16.0). Matty for Android hosts Steam's, Hytale's and Twitch's pages
// in a window of its own and catches the address they end at. On a desktop
// people are signed in to those services in their browser already, with their
// password manager and passkeys, and the services turn embedded browsers
// away, so Matty Plasma opens that browser instead.
//
// The callback then connects nothing and spends nothing: it shows a page that
// hands the raw query to Matty, through Matty's own address, and Matty
// finishes with app-finish as it always has. So the defence is the one
// every app sign-in has: only the session that started it can finish it.
// Somebody who starts one and gets another person to open its address has it
// handed to that person's own Matty, which did not start it and drops it.
//
// The address also names this server (accountReturnFrom). A person can be
// signed in to several, and one of them can be hostile: it could answer their
// Matty with an address whose state is its owner's own, live on this server,
// and lead the browser here halfway. Matty would then hand the hostile one an
// answer that is good here. So Matty takes an answer only from the server it
// asked, which is what "iss" is for in RFC 9207.
//
// Matty Plasma runs on desktop computers only, so a browser that says it is
// on a phone or a tablet is handed nothing (accountReturnHandheld): the state
// is spent there and the page says Finish in Matty, as for Matty for
// Android's.

// accountReturnPlasma is the scheme of Matty Plasma's addresses, its desktop
// file's MimeType. It is the only one a sign-in is ever handed to: app-connect
// refuses every other, so no page of this server's opens another app.
const accountReturnPlasma = "ceo.villa.mattyplasma"

// maxAccountReturnQuery is the longest query handed over, short of what
// app-finish reads (maxAccountAppFinishBytes) with its JSON around it.
const maxAccountReturnQuery = 7 << 10

// accountReturnFrom is the first parameter of a handed-back address: the
// callback of this server that the service ended at. It is not the service's,
// and Matty takes it off before app-finish gets the query.
const accountReturnFrom = "from"

// accountReturnQuery is a raw query with nothing in it but the characters an
// address may have. Anything else was put there by hand.
var accountReturnQuery = regexp.MustCompile(`^[A-Za-z0-9\-._~!$&'()*+,;=:@/?%]+$`)

// accountReturnHandheld is the User-Agent of a browser that says it is on a
// phone or a tablet, where Matty Plasma does not run.
var accountReturnHandheld = regexp.MustCompile(`(?i)android|iphone|ipad|ipod`)

// readAppReturn is app-connect's body: the scheme Matty wants its sign-in
// handed back to, or "" from an app with a sign-in window of its own, which
// sends {}. Not readable when it asks for any other scheme.
func readAppReturn(r *http.Request) (scheme string, readable bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAccountAppFinishBytes+1))
	if err != nil || len(raw) > maxAccountAppFinishBytes {
		return "", false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", true
	}

	var body struct {
		ReturnTo string `json:"returnTo"`
	}
	if json.Unmarshal(raw, &body) != nil || (body.ReturnTo != "" && body.ReturnTo != accountReturnPlasma) {
		return "", false
	}

	return body.ReturnTo, true
}

// writeAppStart is app-connect's answer. returnTo is there only when it was
// asked for, and says that this server knows of it: one before 4.16.0 leaves
// it out, and would spend the sign-in in the browser.
func writeAppStart(w http.ResponseWriter, location, finishAt, scheme string) {
	answer := map[string]any{"url": location, "finishAt": finishAt, "expiresIn": accountTicketSeconds}
	if scheme != "" {
		answer["returnTo"] = scheme
	}

	writeJSON(w, http.StatusOK, answer)
}

// accountReturnAddress is where a callback's page sends the person: Matty,
// with the service in the path, this server's callback, and the query as it
// came. "" when the query cannot be a service's. ended is the callback as the
// service was given it, for Steam with the state behind it.
func accountReturnAddress(scheme, service, ended, rawQuery string) string {
	callback, _, _ := strings.Cut(ended, "?")
	if scheme != accountReturnPlasma || callback == "" || len(rawQuery) > maxAccountReturnQuery ||
		!accountReturnQuery.MatchString(rawQuery) {
		return ""
	}

	return scheme + ":/" + service + "?" + accountReturnFrom + "=" + url.QueryEscape(callback) + "&" + rawQuery
}

// accountReturn is where a callback for Steam or Hytale hands its query, or
// "" when its state is not a live one of a sign-in that Matty started in the
// person's own browser, or that browser says it is on a phone or a tablet. The
// state stays: app-finish is what spends it.
func (p *Plugin) accountReturn(prov *accountProvider, query url.Values, r *http.Request, nowMS int64) string {
	states := query["state"]
	if len(states) != 1 || !accountHexToken.MatchString(states[0]) || accountReturnHandheld.MatchString(r.UserAgent()) {
		return ""
	}

	raw, appErr := p.API.KVGet(prov.stateKey(states[0]))
	if appErr != nil || len(raw) == 0 {
		return ""
	}

	var st accountState
	if json.Unmarshal(raw, &st) != nil || st.Provider != prov.id || st.User == "" || st.Mode != accountModeApp ||
		nowMS-st.At > accountStateMS || st.At > nowMS+accountStateMS {
		return ""
	}

	return accountReturnAddress(st.ReturnTo, prov.id, st.Return, r.URL.RawQuery)
}

// twitchReturn is accountReturn for Twitch, whose states are its own.
func (p *Plugin) twitchReturn(query url.Values, r *http.Request, nowMS int64) string {
	states := query["state"]
	if len(states) != 1 || !twitchHexToken.MatchString(states[0]) || accountReturnHandheld.MatchString(r.UserAgent()) {
		return ""
	}

	raw, appErr := p.API.KVGet(kvTwitchStatePrefix + states[0])
	if appErr != nil || len(raw) == 0 {
		return ""
	}

	var st twitchState
	if json.Unmarshal(raw, &st) != nil || st.User == "" || st.Mode != accountModeApp ||
		nowMS-st.At > twitchStateMS || st.At > nowMS+twitchStateMS {
		return ""
	}

	return accountReturnAddress(st.ReturnTo, twitchWords.id, st.Redirect, r.URL.RawQuery)
}

// accountReturnScript opens Matty as the page loads. The browser asks the
// person first, and the button is for one that waits to be pressed.
const accountReturnScript = `location.href=document.getElementById("open").href`

var accountReturnScriptHash = func() string {
	sum := sha256.Sum256([]byte(accountReturnScript))

	return base64.StdEncoding.EncodeToString(sum[:])
}()

var accountReturnTemplate = template.Must(template.New("return").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>{{.Brand}} · Back to Matty</title>
<style>` + signInPageStyle + `
a { display: inline-block; margin-top: 1.25rem; padding: 0.5rem 1.1rem; background: #e6e6e6; color: #0b0b0b; border-radius: 6px; font-weight: 600; text-decoration: none; }
a:focus-visible { outline: 2px solid #8ab4ff; outline-offset: 2px; }
.small { margin-top: 1.25rem; color: #a0a0a0; font-size: 0.85rem; }
</style>
</head>
<body>
<main>
<h1>Back to Matty</h1>
<p>Your browser may ask whether to open Matty. Say yes, and Matty finishes connecting {{.Service}}. Then you can close this page.</p>
<a id="open" href="{{.Open}}">Open Matty</a>
<p class="small">Did you not press Connect {{.Service}} in Matty yourself? Then close this page, and nothing is connected. Do not share its address.</p>
</main>
<script>` + accountReturnScript + `</script>
</body>
</html>
`))

// writeReturnPage is the callback's answer when Matty is to finish: the same
// headers as every page here, with this page's own script allowed.
func (p *Plugin) writeReturnPage(w http.ResponseWriter, service, address string) {
	var body bytes.Buffer
	err := accountReturnTemplate.Execute(&body, map[string]any{
		"Brand": p.brandName(), "Service": service,
		// Built from this server's own scheme and a query of plain address
		// characters (accountReturnAddress), so it is not a script.
		"Open": template.URL(address), //nolint:gosec
	})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Security-Policy", signInPageCSP(accountReturnScriptHash))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}
