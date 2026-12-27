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

/** Requests one page load may make, well under the collector's burst limit of about 20 per address. */
export const MAX_REQUESTS = 15
/** Of those, the most that actions may use, so the page view and leaving the page still fit. */
export const MAX_ACTIONS = 10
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
        return url.protocol === 'https:' || url.protocol === 'http:' ? url.origin : ''
    } catch {
        return ''
    }
}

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
    let requests = 0
    let actions = 0
    let cache = ''
    let foregroundMs = 0
    let visibleSince = null

    const enabled = () => host() === STATS.hostname && !optedOut()

    const send = (name, data) => {
        if (!page || requests >= MAX_REQUESTS || !enabled()) return
        requests++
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
    }

    const onVisibility = () => {
        const doc = globalThis.document
        if (!doc) return
        if (doc.visibilityState === 'hidden') {
            if (visibleSince === null) return
            foregroundMs += now() - visibleSince
            visibleSince = null
            send('hide', { seconds: roundSeconds(foregroundMs), mode: displayMode() })
        } else if (visibleSince === null) {
            visibleSince = now()
        }
    }

    return {
        /** The application is ready: count the page view and start timing the foreground. Once per page load. */
        start({ path, title }) {
            if (page) return
            page = { path, title, referrer: referrerOrigin(globalThis.document?.referrer ?? '') }
            visibleSince = globalThis.document?.visibilityState === 'hidden' ? null : now()
            globalThis.document?.addEventListener('visibilitychange', onVisibility)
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
            if (!allowed || !page || requests >= MAX_REQUESTS || !enabled()) return
            actions++
            send(name, allowed)
        },
        stop() {
            globalThis.document?.removeEventListener('visibilitychange', onVisibility)
        },
    }
}

export const stats = createStats()
