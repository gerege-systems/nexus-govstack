/*
 * Gerege Nexus — app SDK (tabs), protocol v1.
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 *
 * Load it from your app's page:
 *
 *   <script src="https://<nexus host>/app-sdk.js"></script>
 *   const app = window.NexusApp;
 *   app.launchToken          // id_token: verify against <issuer>/.well-known/jwks.json
 *   await app.ready();       // the host stops showing its spinner
 *   await app.invoke("openLink", { url: "https://example.mn" });
 *   app.on("theme-changed", ({ scheme, look }) => ...);
 *
 * The host passes `nexus_launch` (the token) and `nexus_host` (its origin) in
 * the URL fragment, and `nexus_look` (what the platform wears), which is put on
 * <html> as data-nexus-look for your style sheet. Requests are addressed to that origin only, and replies
 * are accepted only from the parent window on that origin. Outside a host
 * (`app.inHost === false`) every invoke rejects, so the same page can run on
 * its own. docs/APPS.md in the Nexus repository is the reference.
 */
(function () {
  "use strict";
  if (window.NexusApp) return;

  var fragment = new URLSearchParams(location.hash.slice(1));
  var token = fragment.get("nexus_launch");
  var host = fragment.get("nexus_host");
  var look = fragment.get("nexus_look");
  // Take the launch parameters out of the address bar so they do not end up
  // in a bookmark, a shared link or the app's own analytics.
  if (token || host) {
    fragment.delete("nexus_launch");
    fragment.delete("nexus_host");
    fragment.delete("nexus_look");
    var rest = fragment.toString();
    history.replaceState(history.state, "", location.pathname + location.search + (rest ? "#" + rest : ""));
  }
  try {
    host = host && new URL(host).origin;
  } catch {
    host = null;
  }
  var inHost = !!host && window.parent !== window;
  // For a style sheet that follows the platform's look (/look/look.css of the blocks).
  if (inHost && /^[a-z]{1,20}$/.test(look || "")) document.documentElement.setAttribute("data-nexus-look", look);

  var pending = {};
  var listeners = {};
  var counter = 0;

  window.addEventListener("message", function (event) {
    if (!inHost || event.source !== window.parent || event.origin !== host) return;
    var data = event.data;
    if (!data || data.nexus !== "app" || data.v !== 1) return;
    if (typeof data.id === "string" && pending[data.id]) {
      var call = pending[data.id];
      delete pending[data.id];
      if (data.ok) call.resolve(data.value);
      else call.reject(new Error(String(data.value)));
    } else if (typeof data.event === "string" && listeners[data.event]) {
      listeners[data.event].slice().forEach(function (fn) {
        try { fn(data.payload); } catch (e) { setTimeout(function () { throw e; }); }
      });
    }
  });

  function invoke(method, params) {
    if (!inHost) return Promise.reject(new Error("not running inside a Nexus host"));
    var id = "m" + (++counter) + "_" + Math.random().toString(36).slice(2, 10);
    return new Promise(function (resolve, reject) {
      pending[id] = { resolve: resolve, reject: reject };
      window.parent.postMessage({ nexus: "app", v: 1, id: id, method: method, params: params || {} }, host);
      setTimeout(function () {
        if (pending[id]) {
          delete pending[id];
          reject(new Error("the host did not answer " + method));
        }
      }, 20000);
    });
  }

  window.NexusApp = Object.freeze({
    version: "1",
    inHost: inHost,
    hostOrigin: inHost ? host : null,
    launchToken: token,
    invoke: invoke,
    on: function (event, fn) {
      (listeners[event] = listeners[event] || []).push(fn);
      return function () {
        listeners[event] = (listeners[event] || []).filter(function (f) { return f !== fn; });
      };
    },
    ready: function () { return invoke("ready"); },
    close: function () { return invoke("close"); },
    setTitle: function (title) { return invoke("setTitle", { title: title }); },
    openLink: function (url) { return invoke("openLink", { url: url }); },
    theme: function () { return invoke("theme"); },
    refreshToken: function () {
      return invoke("getLaunchToken").then(function (v) { return v.token; });
    },
  });
})();
