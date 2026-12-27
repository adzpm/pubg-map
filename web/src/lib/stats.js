import { MAPS } from '@/data/maps'
import { isOverlay } from '@/lib/overlay'

/**
 * Anonymous usage counting for the published site, sent to the owner's own Umami. This module is the only
 * place that talks to it; what it sends is described in the README ("Usage counting").
 */
export const STATS = {
    endpoint: 'https://stats.adz.pm/api/send',
    website: 'eb6c3a04-d554-446c-9a69-b22d3b5304b7',
    /** The only host that counts: a local run, a preview or a fork's deployment sends nothing. */
    hostname: 'pubg.adz.pm',
}

const MAP_IDS = MAPS.map((m) => m.id)
const ON_OFF = ['on', 'off']

/**
 * Every event the site may send and the only details it may carry: each detail is one of a fixed list of
 * words, or SECONDS. Anything else is dropped before it leaves the page.
 */
export const SECONDS = 'seconds'
export const EVENTS = {
    map: { map: MAP_IDS, via: ['list', 'key', 'history'] },
    layer: { layer: ['grid', 'secrets', 'vehicles'], state: ON_OFF, via: ['window', 'key'] },
    explore: { map: MAP_IDS },
    about: { page: ['home', 'map'] },
    dev: { state: ON_OFF },
    install: {},
    hide: { seconds: SECONDS, mode: ['browser', 'standalone', 'overlay'] },
}

/** Actions one page load may send. */
export const MAX_ACTIONS = 10
/**
 * Foreground-time reports one page load may send, apart from the actions so neither can use up the other. The
 * last one is kept for leaving the page (pagehide), so it always fits.
 */
export const MAX_HIDES = 4
/** All requests of a page load: the page view, the actions and the hides, under the collector's burst of about 20. */
export const MAX_REQUESTS = 1 + MAX_ACTIONS + MAX_HIDES
/** Foreground time is sent rounded to this many seconds, and never more than a day. */
export const ROUND_SECONDS = 10
const MAX_SECONDS = 24 * 60 * 60

const CACHE_TOKEN = /^[\w.~+/=-]{1,4096}$/
const LANGUAGE = /^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{1,8}){0,3}$/

/** True when the browser or the person asked not to be counted. */
export const optedOut = () => {
    const nav = globalThis.navigator ?? {}
    if (nav.doNotTrack === '1' || nav.doNotTrack === 'yes' || globalThis.doNotTrack === '1') return true
    if (nav.globalPrivacyControl === true) return true
    try {
        return globalThis.localStorage?.getItem('umami.disabled') != null
    } catch {
        // storage the browser refuses to open: take that as a no as well
        return true
    }
}

/** The details of an event if they are exactly the allowed ones, else null. */
const allowedData = (name, data) => {
    const schema = Object.hasOwn(EVENTS, name) ? EVENTS[name] : null
    if (!schema || !data || typeof data !== 'object') return null
    const keys = Object.keys(schema)
    if (Object.keys(data).length !== keys.length) return null
    const ok = keys.every((key) => {
        const value = data[key]
        if (schema[key] === SECONDS) return Number.isInteger(value) && value >= 0 && value <= MAX_SECONDS
        return schema[key].includes(value)
    })
    return ok ? { ...data } : null
}

/** Only where a visit came from: the origin of an http(s) referrer, never its path or query. */
const referrerOrigin = (referrer) => {
    try {
        const url = new URL(referrer)
        if (url.protocol !== 'https:' && url.protocol !== 'http:') return ''
        return publicHost(url.hostname) ? url.origin : ''
    } catch {
        return ''
    }
}

/** A host on the public web: not an address, not localhost, not a one-label or local-network name. */
const publicHost = (host) =>
    host.includes('.') &&
    !host.startsWith('[') &&
    !/^[\d.]+$/.test(host) &&
    !/\.(?:local|localhost|internal|intranet|lan|home|corp|home\.arpa|test|example|invalid)\.?$/.test(host)

const language = () => {
    const lang = globalThis.navigator?.language ?? ''
    return LANGUAGE.test(lang) ? lang : ''
}

const screenSize = () => {
    const w = Math.round(globalThis.screen?.width ?? 0)
    const h = Math.round(globalThis.screen?.height ?? 0)
    return w > 0 && h > 0 ? `${w}x${h}` : ''
}

const displayMode = () => {
    if (isOverlay()) return 'overlay'
    try {
        return globalThis.matchMedia?.('(display-mode: standalone)').matches ? 'standalone' : 'browser'
    } catch {
        return 'browser'
    }
}

export const roundSeconds = (ms) =>
    Math.min(MAX_SECONDS, Math.round(Math.max(0, ms) / 1000 / ROUND_SECONDS) * ROUND_SECONDS)

/**
 * A counter for one page load. `host` and `fetchFn` are there for the tests; the site uses the instance below.
 * Nothing here throws, waits or retries: a request that fails or is blocked is simply lost.
 */
export const createStats = ({
    host = () => globalThis.location?.hostname,
    fetchFn = (...args) => globalThis.fetch(...args),
    now = () => Date.now(),
} = {}) => {
    let page = null
    let actions = 0
    let hides = 0
    let cache = ''
    let foregroundMs = 0
    let reportedSeconds = 0
    let visibleSince = null

    const enabled = () => host() === STATS.hostname && !optedOut()

    /** Sends one request; false when nothing went out (not ready, another host, or a no). */
    const send = (name, data) => {
        if (!page || !enabled()) return false
        const payload = {
            website: STATS.website,
            hostname: STATS.hostname,
            url: page.path,
            title: page.title,
            referrer: page.referrer,
            language: language(),
            screen: screenSize(),
        }
        if (name) Object.assign(payload, { name, data })
        const headers = { 'Content-Type': 'application/json' }
        if (cache) headers['x-umami-cache'] = cache
        try {
            Promise.resolve(
                fetchFn(STATS.endpoint, {
                    method: 'POST',
                    headers,
                    body: JSON.stringify({ type: 'event', payload }),
                    credentials: 'omit',
                    keepalive: true,
                    referrerPolicy: 'no-referrer',
                }),
            )
                .then((res) => (res?.ok ? res.json() : null))
                .then((reply) => {
                    // the visit's token, so later requests of this page stay one visit; kept in memory only
                    if (typeof reply?.cache === 'string' && CACHE_TOKEN.test(reply.cache)) cache = reply.cache
                })
                .catch(() => {})
        } catch {
            // no fetch, or it refused the request: nothing to do
        }
        return true
    }

    const pauseForeground = () => {
        if (visibleSince === null) return
        foregroundMs += now() - visibleSince
        visibleSince = null
    }

    /**
     * Report the foreground time not reported yet, so the reports of a page load add up to its foreground time.
     * Time that does not fit (budget spent, under the rounding) waits for the next report; the last slot is kept
     * for leaving the page.
     */
    const reportForeground = (leaving) => {
        const seconds = roundSeconds(foregroundMs) - reportedSeconds
        if (seconds <= 0 || hides >= (leaving ? MAX_HIDES : MAX_HIDES - 1)) return
        if (!send('hide', { seconds, mode: displayMode() })) return
        hides++
        reportedSeconds += seconds
    }

    const onVisibility = () => {
        if (globalThis.document?.visibilityState === 'hidden') {
            pauseForeground()
            // the overlay is hidden and shown with a hotkey all through a game: that is not leaving, so its
            // time is reported when the overlay's page goes away
            if (!isOverlay()) reportForeground(false)
        } else if (visibleSince === null) {
            visibleSince = now()
        }
    }

    // the page goes away (closed, reloaded, left, or the overlay quits); it may come back from the back/forward
    // cache, and then the visibility change starts the clock again
    const onPageHide = () => {
        pauseForeground()
        reportForeground(true)
    }

    return {
        /** The application is ready: count the page view and start timing the foreground. Once per page load. */
        start({ path, title }) {
            if (page) return
            page = { path, title, referrer: referrerOrigin(globalThis.document?.referrer ?? '') }
            visibleSince = globalThis.document?.visibilityState === 'hidden' ? null : now()
            globalThis.document?.addEventListener('visibilitychange', onVisibility)
            globalThis.addEventListener?.('pagehide', onPageHide)
            send()
        },
        /** The page shown changed (another map): later events carry its address. Sends nothing. */
        at({ path, title }) {
            if (page) page = { ...page, path, title }
        },
        /** Count an action; dropped unless its name and details are exactly ones listed in EVENTS. */
        track(name, data = {}) {
            if (name === 'hide' || actions >= MAX_ACTIONS) return
            const allowed = allowedData(name, data)
            if (allowed && send(name, allowed)) actions++
        },
        stop() {
            globalThis.document?.removeEventListener('visibilitychange', onVisibility)
            globalThis.removeEventListener?.('pagehide', onPageHide)
        },
    }
}

export const stats = createStats()
