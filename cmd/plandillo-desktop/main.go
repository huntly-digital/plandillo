//go:build desktop

// Spike for PLD-194: opens the Plandillo UI served by a separately started plandillo process
// (PLANDILLO_DESKTOP_URL, default http://127.0.0.1:7878/) in a Wails v3 window, runs a check
// script on that page and writes every report the page posts back as one JSON line.
// It is not the desktop application; PLD-195 and PLD-196 build that.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func main() {
	url := os.Getenv("PLANDILLO_DESKTOP_URL")
	if url == "" {
		url = "http://127.0.0.1:7878/"
	}
	out := os.Getenv("PLANDILLO_SPIKE_OUT")
	if out == "" {
		out = "data/spike-report.jsonl"
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()

	log := func(what string) { fmt.Println(time.Now().Format(time.TimeOnly), what) }
	app := application.New(application.Options{
		Name: "Plandillo Spike",
		// With ApplicationShouldTerminateAfterLastWindowClosed the first run quit at Hide(): the real app
		// must keep it false and hide on close (PLD-196).
		// The page has no Wails runtime (it is not served by the asset server), but WKWebView's
		// script message handler "external" still reaches Go, and the server's CSP does not cover it.
		RawMessageHandler: func(_ application.Window, msg string, origin *application.OriginInfo) {
			o := ""
			if origin != nil {
				o = origin.Origin
			}
			line := fmt.Sprintf(`{"ts":%q,"origin":%q,"report":%s}`, time.Now().Format(time.RFC3339), o, msg)
			if !json.Valid([]byte(line)) {
				line = fmt.Sprintf(`{"ts":%q,"origin":%q,"raw":%q}`, time.Now().Format(time.RFC3339), o, msg)
			}
			fmt.Println(line)
			fmt.Fprintln(f, line)
		},
	})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "Plandillo (spike)",
		URL:    url,
		Width:  1200,
		Height: 800,
		JS:     checkScript,
		// Seam check: traffic lights over the page, the top 44 px drag the window, no system title text.
		Mac: application.MacWindow{TitleBar: application.MacTitleBarHiddenInset, InvisibleTitleBarHeight: 44},
	})
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) { log("window closed by user"); app.Quit() })
	if os.Getenv("PLANDILLO_SPIKE_KEEP") == "" { // KEEP: leave the window alone, e.g. to sign in to a remote installation
		go func() {
			time.Sleep(12 * time.Second)
			log("hide")
			win.Hide() // the page logs visibilitychange; the SPA closes its SSE stream when hidden
			time.Sleep(4 * time.Second)
			log("show")
			win.Show()
			time.Sleep(30 * time.Second)
			log("quit")
			app.Quit()
		}()
	}
	err = app.Run()
	log(fmt.Sprintf("Run returned: %v", err))
	if err != nil {
		os.Exit(1)
	}
}

// checkScript runs once the page has loaded. Phases: load (environment), sse (write + live
// update), upload (image over 2 MB), final (visibility log after Hide/Show).
const checkScript = `(() => {
  const t0 = performance.now();
  const now = () => Math.round(performance.now() - t0);
  const r = {
    href: location.href, ua: navigator.userAgent, isSecureContext: window.isSecureContext,
    serviceWorker: 'serviceWorker' in navigator, swRegistrations: null,
    clipboard: typeof navigator.clipboard, clipboardWrite: null,
    publicKeyCredential: typeof window.PublicKeyCredential, platformAuthenticator: null, notification: typeof Notification,
    localStorage: null, authMe: null, windowOpen: null, blankClick: null, downloadClick: null,
    sse: {}, upload: null, visibility: [], errors: [],
  };
  const report = (phase) => {
    try { window.webkit.messageHandlers.external.postMessage(JSON.stringify({ phase, t: now(), ...r })); }
    catch (e) { console.error('spike report failed', e); }
  };
  const fail = (what, e) => r.errors.push(what + ': ' + ((e && e.message) || e));
  const json = (method, url, body) => fetch(url, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
    .then(async (res) => ({ status: res.status, body: await res.json().catch(() => null) }));

  try { localStorage.setItem('spike', '1'); r.localStorage = localStorage.getItem('spike') === '1'; } catch (e) { r.localStorage = String(e); }
  try { const w = window.open('https://plandillo.dev/?spike=open', '_blank'); r.windowOpen = w === null ? 'null' : typeof w; } catch (e) { r.windowOpen = String(e); }
  try {
    const a = document.createElement('a'); a.href = 'https://plandillo.dev/?spike=blank'; a.target = '_blank'; a.rel = 'noopener';
    document.body.appendChild(a); a.click(); a.remove(); r.blankClick = 'clicked, no error';
  } catch (e) { r.blankClick = String(e); }
  try {
    const a = document.createElement('a'); a.href = 'data:text/plain,plandillo%20spike'; a.download = 'plandillo-spike.txt';
    document.body.appendChild(a); a.click(); a.remove(); r.downloadClick = 'clicked, no error (look for plandillo-spike.txt in Downloads)';
  } catch (e) { r.downloadClick = String(e); }

  const es = new EventSource('/api/events');
  const esStart = performance.now();
  let postAt = 0;
  es.onerror = () => { r.sse.errors = (r.sse.errors || 0) + 1; };
  es.onmessage = (ev) => {
    r.sse.messages = (r.sse.messages || 0) + 1;
    if (postAt && r.sse.firstMsgMs == null) { r.sse.firstMsgMs = Math.round(performance.now() - postAt); r.sse.firstMsg = String(ev.data).slice(0, 160); report('sse'); }
  };
  document.addEventListener('visibilitychange', () => r.visibility.push({ t: now(), state: document.visibilityState, sseReadyState: es.readyState }));

  Promise.all([
    fetch('/api/auth/me').then(async (res) => { r.authMe = { status: res.status, body: (await res.text()).slice(0, 200) }; }).catch((e) => fail('authMe', e)),
    navigator.serviceWorker
      ? new Promise((ok) => setTimeout(ok, 1500)).then(() => navigator.serviceWorker.getRegistrations()).then((rs) => { r.swRegistrations = rs.map((x) => ((x.active || x.installing || x.waiting || {}).scriptURL) || 'none'); }).catch((e) => fail('sw', e))
      : Promise.resolve(),
    navigator.clipboard && navigator.clipboard.writeText
      ? navigator.clipboard.writeText('plandillo spike').then(() => { r.clipboardWrite = 'ok'; }, (e) => { r.clipboardWrite = String(e); })
      : Promise.resolve((r.clipboardWrite = 'no writeText')),
    window.PublicKeyCredential && PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable
      ? PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable().then((v) => { r.platformAuthenticator = v; }, (e) => { r.platformAuthenticator = String(e); })
      : Promise.resolve((r.platformAuthenticator = 'no API')),
  ]).then(() => report('load'));

  es.onopen = async () => {
    r.sse.openMs = Math.round(performance.now() - esStart);
    if (location.hostname !== '127.0.0.1') { r.sse.skipped = 'writes run only against 127.0.0.1'; report('upload'); return; }
    try {
      let list = await (await fetch('/api/projects')).json();
      list = Array.isArray(list) ? list : (list.items || list.projects || []);
      let project = list[0];
      if (!project) { const res = await json('POST', '/api/projects', { name: 'Spike', slug: 'spike', key: 'SPK' }); r.sse.project = res; project = res.body; }
      postAt = performance.now();
      const res = await json('POST', '/api/tasks', { project_id: project.id, title: 'spike ' + new Date().toISOString() });
      r.sse.postStatus = res.status; r.sse.postMs = Math.round(performance.now() - postAt);
      r.sse.task = res.body && (res.body.code || res.body.id);
      if (res.status === 201) await upload(res.body.code || res.body.id);
    } catch (e) { fail('write', e); }
    report('upload');
  };

  async function upload(ref) {
    const n = 900, c = document.createElement('canvas'); c.width = c.height = n;
    const ctx = c.getContext('2d'), img = ctx.createImageData(n, n);
    for (let i = 0; i < img.data.length; i += 65536) crypto.getRandomValues(img.data.subarray(i, Math.min(i + 65536, img.data.length)));
    ctx.putImageData(img, 0, 0);
    const blob = await new Promise((ok) => c.toBlob(ok, 'image/png'));
    const b64 = await new Promise((ok, no) => { const fr = new FileReader(); fr.onload = () => ok(fr.result.split(',')[1]); fr.onerror = no; fr.readAsDataURL(blob); });
    const t = performance.now();
    const res = await json('POST', '/api/tasks/' + ref + '/images', { data: b64 });
    r.upload = { pngBytes: blob.size, status: res.status, ms: Math.round(performance.now() - t), body: JSON.stringify(res.body).slice(0, 200) };
  }

  setTimeout(() => report('final'), 25000);
})();`
