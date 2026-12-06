// The desktop app (Wails, WKWebView) marks its WebView with "Plandillo/<version>" in the User-Agent. Its window.open,
// target="_blank" and a[download] do nothing; outside links go to the system browser through the WebView's message handler.
export const isDesktop = /\bPlandillo\/\S+/.test(navigator.userAgent)

type Bridge = { postMessage(message: string): void }

/** Opens an http(s) URL in the system browser; without the app's bridge (a plain browser) nothing happens. */
export function openExternal(url: string) {
  const w = window as { webkit?: { messageHandlers?: { external?: Bridge } }; chrome?: { webview?: Bridge } }
  try { (w.webkit?.messageHandlers?.external ?? w.chrome?.webview)?.postMessage(JSON.stringify({ open: url })) } catch { /* no bridge */ }
}
