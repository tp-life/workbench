/*
 * Dashbord / Workbench Iframe Hybrid Bridge SDK (`/sdk/dashbord-embed-sdk.js`, Architecture Plan §6.5).
 *
 * Designed for external programs embedded in Dashbord's strict opaque-origin iframe sandbox
 * (`sandbox="allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals"`,
 * NEVER `allow-same-origin`).
 *
 * Security & Isolation Model:
 *   1. The iframe runs under a unique opaque origin (`Origin: null`) with zero access to the host's
 *      cookies, IndexedDB, localStorage, or `/api/*` endpoints.
 *   2. On `DashbordEmbed.connect()`, the SDK sends a `hello` handshake to `window.parent` and
 *      receives a one-time per-frame `channelNonce` inside a private closure.
 *   3. Every subsequent RPC request/response (`ui.confirm`, `ui.toast`, `media.*`, `notify`,
 *      `capabilities.call`, `route.push`) carries `channelNonce` and is gated by the host's
 *      connector permission checks and 4-gate CapabilityBroker.
 *   4. When opened directly in a standalone browser tab (`window.parent === window`), `connect()`
 *      resolves immediately with `embedded: false` and local fallbacks so the same page works both
 *      standalone and embedded.
 */
;(function (globalScope) {
  'use strict'

  var NS = 'dashbord-embed-v1'
  var LEGACY_NS = 'workbench-embed-v1'
  var SDK_VERSION = '1.0.0'
  var STYLE_EL_ID = 'dashbord-embed-tokens'

  function systemTheme() {
    try {
      return globalScope.matchMedia && globalScope.matchMedia('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
    } catch (_e) {
      return 'light'
    }
  }

  function sanitizeCssVarName(name) {
    return typeof name === 'string' && /^--[a-zA-Z0-9_-]{1,64}$/.test(name) ? name : ''
  }

  function sanitizeCssVarValue(val) {
    if (typeof val !== 'string') return ''
    var trimmed = val.trim()
    if (!trimmed || trimmed.length > 256 || /[;{}<>\\]/.test(trimmed)) return ''
    return trimmed
  }

  function applyThemeAndTokens(theme, cssVars, autoApply) {
    if (autoApply === false || typeof document === 'undefined' || !document.documentElement) return
    var normalized = theme === 'dark' ? 'dark' : 'light'
    document.documentElement.dataset.theme = normalized
    document.documentElement.style.colorScheme = normalized

    if (cssVars && typeof cssVars === 'object') {
      var pairs = []
      var keys = Object.keys(cssVars)
      for (var i = 0; i < keys.length; i++) {
        var k = sanitizeCssVarName(keys[i])
        var v = sanitizeCssVarValue(cssVars[keys[i]])
        if (k && v) pairs.push(k + ': ' + v + ';')
      }
      if (pairs.length > 0 && document.head) {
        var styleEl = document.getElementById(STYLE_EL_ID)
        if (!styleEl) {
          styleEl = document.createElement('style')
          styleEl.id = STYLE_EL_ID
          document.head.appendChild(styleEl)
        }
        styleEl.textContent = ':root {\n  ' + pairs.join('\n  ') + '\n}'
      }
    }
  }

  function randomReqId() {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return crypto.randomUUID()
    }
    return 'req_' + Math.random().toString(36).slice(2) + '_' + Date.now().toString(36)
  }

  function isEmbeddedWindow() {
    try {
      return typeof window !== 'undefined' && window.parent && window.parent !== window
    } catch (_e) {
      return true
    }
  }

  function createStandaloneBridge(opts) {
    var autoTheme = !opts || opts.autoTheme !== false
    var curTheme = systemTheme()
    applyThemeAndTokens(curTheme, null, autoTheme)

    var themeListeners = new Set()
    var routeListeners = new Set()
    var mq = null
    var onMq = function () {
      var next = systemTheme()
      if (next === curTheme) return
      curTheme = next
      applyThemeAndTokens(curTheme, null, autoTheme)
      themeListeners.forEach(function (fn) {
        try {
          fn(curTheme)
        } catch (_e) {}
      })
    }
    try {
      if (globalScope.matchMedia) {
        mq = globalScope.matchMedia('(prefers-color-scheme: dark)')
        if (mq.addEventListener) mq.addEventListener('change', onMq)
      }
    } catch (_e) {}

    return {
      embedded: false,
      connectorId: '',
      connectorName: '',
      grantedPermissions: [],
      getTheme: function () {
        return curTheme
      },
      getTokens: function () {
        return {}
      },
      onThemeChange: function (cb) {
        themeListeners.add(cb)
        return function () {
          themeListeners.delete(cb)
        }
      },
      getRoute: function () {
        return typeof location !== 'undefined' ? location.hash.replace(/^#\/?/, '') : ''
      },
      pushRoute: function (subRoute) {
        if (typeof history !== 'undefined' && history.replaceState) {
          var clean = String(subRoute || '').replace(/^#\/?/, '')
          history.replaceState(null, '', clean ? '#' + clean : location.pathname + location.search)
        }
      },
      onRouteChange: function (cb) {
        routeListeners.add(cb)
        return function () {
          routeListeners.delete(cb)
        }
      },
      ui: {
        confirm: function (confirmOpts) {
          var msg = (confirmOpts && (confirmOpts.title ? confirmOpts.title + '\n' + (confirmOpts.description || '') : confirmOpts.description)) || '确认执行操作？'
          var ok = typeof window !== 'undefined' && typeof window.confirm === 'function' ? window.confirm(msg) : false
          return Promise.resolve({ confirmed: ok, extraChecked: false })
        },
        toast: function (input) {
          var text = typeof input === 'string' ? input : input && input.message ? input.message : ''
          if (text && typeof console !== 'undefined') console.info('[DashbordEmbed standalone toast]', text)
          return Promise.resolve()
        },
      },
      media: {
        playMain: function () {
          return Promise.reject(new Error('standalone mode: host media service unavailable'))
        },
        pauseMain: function () {
          return Promise.resolve()
        },
        playAmbient: function () {
          return Promise.reject(new Error('standalone mode: host media service unavailable'))
        },
        stopAmbient: function () {
          return Promise.resolve()
        },
        playSfx: function () {
          return Promise.resolve()
        },
      },
      notify: function () {
        return Promise.reject(new Error('standalone mode: host notification center unavailable'))
      },
      capabilities: {
        call: function (capabilityId) {
          return Promise.reject(new Error('standalone mode: host capability unavailable (' + capabilityId + ')'))
        },
      },
      callCapability: function (capabilityId) {
        return Promise.reject(new Error('standalone mode: host capability unavailable (' + capabilityId + ')'))
      },
      destroy: function () {
        if (mq && mq.removeEventListener) mq.removeEventListener('change', onMq)
        themeListeners.clear()
        routeListeners.clear()
      },
    }
  }

  var cachedPromise = null

  function connect(opts) {
    if (cachedPromise && (!opts || !opts.forceReconnect)) {
      return cachedPromise
    }
    if (!isEmbeddedWindow()) {
      cachedPromise = Promise.resolve(createStandaloneBridge(opts))
      return cachedPromise
    }

    var timeoutMs = opts && typeof opts.timeoutMs === 'number' && opts.timeoutMs > 0 ? opts.timeoutMs : 3000
    var autoTheme = !opts || opts.autoTheme !== false
    var targetOrigin = (opts && opts.targetOrigin) || '*'

    cachedPromise = new Promise(function (resolve) {
      var settled = false
      var channelNonce = ''
      var connectorId = ''
      var connectorName = ''
      var grantedPerms = []
      var curTheme = systemTheme()
      var curTokens = {}
      var curRoute = ''

      var themeListeners = new Set()
      var routeListeners = new Set()
      var pending = new Map()

      function sendRaw(payload) {
        if (!window.parent || window.parent === window) return
        window.parent.postMessage(payload, targetOrigin)
      }

      function rpcCall(method, params, callTimeoutMs) {
        if (!channelNonce) {
          return Promise.reject(new Error('DashbordEmbed bridge not initialized'))
        }
        var reqId = randomReqId()
        var waitMs = typeof callTimeoutMs === 'number' && callTimeoutMs > 0 ? callTimeoutMs : 15000
        return new Promise(function (res, rej) {
          var timer = setTimeout(function () {
            if (!pending.has(reqId)) return
            pending.delete(reqId)
            rej(new Error('DashbordEmbed RPC timeout: ' + method))
          }, waitMs)
          pending.set(reqId, {
            resolve: function (v) {
              clearTimeout(timer)
              res(v)
            },
            reject: function (err) {
              clearTimeout(timer)
              rej(err)
            },
          })
          sendRaw({
            ns: NS,
            type: 'rpc',
            channelNonce: channelNonce,
            reqId: reqId,
            method: method,
            params: params || {},
          })
        })
      }

      function onMessage(ev) {
        if (!ev || ev.source !== window.parent) return
        var msg = ev.data
        if (!msg || typeof msg !== 'object') return
        if (msg.ns !== NS && msg.ns !== LEGACY_NS) return

        if (msg.type === 'init') {
          var incomingNonce = String(msg.channelNonce || msg.nonce || '')
          if (!incomingNonce) return
          // Accept initial nonce once; subsequent re-inits must either be first init or match.
          if (channelNonce && incomingNonce !== channelNonce) return
          channelNonce = incomingNonce
          connectorId = String(msg.connectorId || '')
          connectorName = String(msg.connectorName || '')
          grantedPerms = Array.isArray(msg.grantedPerms) ? msg.grantedPerms.slice() : []
          curTheme = msg.theme === 'dark' ? 'dark' : 'light'
          curTokens = msg.cssVars || msg.tokens || {}
          curRoute = String(msg.route || '')
          applyThemeAndTokens(curTheme, curTokens, autoTheme)

          if (!settled) {
            settled = true
            clearTimeout(handshakeTimer)
            resolve(bridge)
          }
          return
        }

        // Reject any message that does not carry the active channelNonce!
        if (!channelNonce || (msg.channelNonce || msg.nonce) !== channelNonce) return

        if (msg.type === 'theme') {
          var nextTheme = msg.theme === 'dark' ? 'dark' : 'light'
          if (msg.cssVars && typeof msg.cssVars === 'object') {
            curTokens = msg.cssVars
          }
          var changed = nextTheme !== curTheme
          curTheme = nextTheme
          applyThemeAndTokens(curTheme, curTokens, autoTheme)
          if (changed) {
            themeListeners.forEach(function (fn) {
              try {
                fn(curTheme)
              } catch (_e) {}
            })
          }
          return
        }

        if (msg.type === 'route') {
          var nextRoute = String(msg.route || '')
          if (nextRoute === curRoute) return
          curRoute = nextRoute
          routeListeners.forEach(function (fn) {
            try {
              fn(curRoute)
            } catch (_e) {}
          })
          return
        }

        if ((msg.type === 'rpc-reply' || msg.type === 'rpc-result') && msg.reqId) {
          var entry = pending.get(msg.reqId)
          if (!entry) return
          pending.delete(msg.reqId)
          if (msg.ok === false || msg.error) {
            entry.reject(new Error(String(msg.error || 'Host RPC error')))
          } else {
            entry.resolve(msg.result)
          }
        }
      }

      window.addEventListener('message', onMessage)

      var bridge = {
        embedded: true,
        get connectorId() {
          return connectorId
        },
        get connectorName() {
          return connectorName
        },
        get grantedPermissions() {
          return grantedPerms.slice()
        },
        getTheme: function () {
          return curTheme
        },
        getTokens: function () {
          return Object.assign({}, curTokens)
        },
        onThemeChange: function (cb) {
          themeListeners.add(cb)
          return function () {
            themeListeners.delete(cb)
          }
        },
        getRoute: function () {
          return curRoute
        },
        pushRoute: function (subRoute) {
          var clean = String(subRoute || '').replace(/^[#/]+/, '')
          curRoute = clean
          if (channelNonce) {
            sendRaw({
              ns: NS,
              type: 'route.push',
              channelNonce: channelNonce,
              route: clean,
            })
          }
        },
        onRouteChange: function (cb) {
          routeListeners.add(cb)
          return function () {
            routeListeners.delete(cb)
          }
        },
        ui: {
          confirm: function (confirmOpts) {
            return rpcCall('ui.confirm', confirmOpts, 120000)
          },
          toast: function (toastInput) {
            var payload = typeof toastInput === 'string' ? { message: toastInput } : toastInput || {}
            return rpcCall('ui.toast', payload, 5000)
          },
        },
        media: {
          playMain: function (track, playOpts) {
            return rpcCall('media.playMain', { track: track, opts: playOpts })
          },
          pauseMain: function () {
            return rpcCall('media.pauseMain', {})
          },
          playAmbient: function (track) {
            return rpcCall('media.playAmbient', { track: track })
          },
          stopAmbient: function () {
            return rpcCall('media.stopAmbient', {})
          },
          playSfx: function (preset) {
            return rpcCall('media.playSfx', { preset: preset || 'chime' })
          },
        },
        notify: function (notifyInput, detailIfString) {
          var payload =
            typeof notifyInput === 'string'
              ? { title: notifyInput, detail: detailIfString }
              : notifyInput || {}
          return rpcCall('notify', payload)
        },
        capabilities: {
          call: function (capabilityId, input, callOpts) {
            return rpcCall(
              'capabilities.call',
              {
                capability: capabilityId,
                input: input === undefined ? {} : input,
                timeoutMs: callOpts && callOpts.timeoutMs,
              },
              callOpts && callOpts.timeoutMs ? callOpts.timeoutMs + 2000 : 15000,
            )
          },
        },
        callCapability: function (capabilityId, input) {
          return rpcCall('capabilities.call', {
            capability: capabilityId,
            input: input === undefined ? {} : input,
          })
        },
        destroy: function () {
          window.removeEventListener('message', onMessage)
          pending.forEach(function (p) {
            p.reject(new Error('DashbordEmbed bridge destroyed'))
          })
          pending.clear()
          themeListeners.clear()
          routeListeners.clear()
          cachedPromise = null
        },
      }

      var handshakeTimer = setTimeout(function () {
        if (settled) return
        settled = true
        window.removeEventListener('message', onMessage)
        resolve(createStandaloneBridge(opts))
      }, timeoutMs)

      sendRaw({ ns: NS, type: 'hello', sdkVersion: SDK_VERSION })
    })

    return cachedPromise
  }

  var api = {
    version: SDK_VERSION,
    isEmbedded: isEmbeddedWindow,
    connect: connect,
  }

  globalScope.DashbordEmbed = api
  globalScope.WorkbenchEmbed = api
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = api
  }
})(typeof globalThis !== 'undefined' ? globalThis : typeof window !== 'undefined' ? window : this)
