import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MAPS } from '@/data/maps'
import {
    EVENTS,
    MAX_ACTIONS,
    MAX_REQUESTS,
    SECONDS,
    STATS,
    createStats,
    optedOut,
    roundSeconds,
    stats,
} from '@/lib/stats'

const PAGE = { path: '/erangel', title: 'Erangel map' }

// what each request may carry: these keys and nothing else, each of this shape
const PAYLOAD_SHAPE = {
    website: (v) => v === STATS.website,
    hostname: (v) => v === STATS.hostname,
    url: (v) => v === '/' || MAPS.some((m) => v === `/${m.id}`),
    title: (v) => typeof v === 'string' && v.length <= 200,
    referrer: (v) => v === '' || /^https?:\/\/[^/?#]+$/.test(v),
    language: (v) => v === '' || /^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{1,8}){0,3}$/.test(v),
    screen: (v) => v === '' || /^\d{1,5}x\d{1,5}$/.test(v),
    name: (v) => Object.hasOwn(EVENTS, v),
    data: (v) => v !== null && typeof v === 'object',
}

const expectAllowed = (body) => {
    expect(Object.keys(body).sort()).toEqual(['payload', 'type'])
    expect(body.type).toBe('event')
    const { payload } = body
    for (const [key, value] of Object.entries(payload)) {
        expect(Object.hasOwn(PAYLOAD_SHAPE, key), `key ${key}`).toBe(true)
        expect(PAYLOAD_SHAPE[key](value), `${key}: ${JSON.stringify(value)}`).toBe(true)
    }
    expect('name' in payload).toBe('data' in payload)
    if (payload.name) {
        const schema = EVENTS[payload.name]
        expect(Object.keys(payload.data).sort()).toEqual(Object.keys(schema).sort())
        for (const [key, value] of Object.entries(payload.data)) {
            if (schema[key] === SECONDS) expect(Number.isInteger(value) && value >= 0).toBe(true)
            else expect(schema[key]).toContain(value)
        }
    }
}

// one sample of every event, with details from its vocabulary
const SAMPLES = {
    map: { map: 'taego', via: 'key' },
    layer: { layer: 'vehicles', state: 'on', via: 'window' },
    explore: { map: 'miramar' },
    about: { page: 'home' },
    dev: { state: 'on' },
    install: {},
}

const okResponse = (cache = 'tok.en') => ({ ok: true, json: async () => ({ cache }) })

const setVisibility = (state) => {
    Object.defineProperty(document, 'visibilityState', { value: state, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0))

describe('stats', () => {
    let fetchFn
    let clock
    let counter

    const make = (host = STATS.hostname) => {
        counter = createStats({ host: () => host, fetchFn, now: () => clock })
        return counter
    }
    const bodies = () => fetchFn.mock.calls.map(([, init]) => JSON.parse(init.body))

    beforeEach(() => {
        localStorage.clear()
        fetchFn = vi.fn(async () => okResponse())
        clock = 1_000_000
        Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    })

    afterEach(() => {
        counter?.stop()
        vi.unstubAllGlobals()
        vi.restoreAllMocks()
    })

    it('declares the endpoint, the website and the host together', () => {
        expect(STATS).toEqual({
            endpoint: 'https://stats.adz.pm/api/send',
            website: 'eb6c3a04-d554-446c-9a69-b22d3b5304b7',
            hostname: 'pubg.adz.pm',
        })
    })

    it('makes no request on any host but the published one', () => {
        for (const host of ['localhost', '127.0.0.1', 'pubg.adz.pm.example.org', 'preview.pubg.adz.pm', '']) {
            const s = make(host)
            s.start(PAGE)
            s.track('map', SAMPLES.map)
            setVisibility('hidden')
            setVisibility('visible')
            s.stop()
        }
        expect(fetchFn).not.toHaveBeenCalled()
    })

    it('the site instance makes no request in a test, which runs on localhost', () => {
        const fetchSpy = vi.fn()
        vi.stubGlobal('fetch', fetchSpy)
        stats.start(PAGE)
        stats.track('map', SAMPLES.map)
        expect(location.hostname).not.toBe(STATS.hostname)
        expect(fetchSpy).not.toHaveBeenCalled()
        stats.stop()
    })

    it('sends one page view on start, as a CORS request without credentials', () => {
        const s = make()
        s.start(PAGE)
        s.start(PAGE)

        expect(fetchFn).toHaveBeenCalledTimes(1)
        const [url, init] = fetchFn.mock.calls[0]
        expect(url).toBe(STATS.endpoint)
        expect(init).toMatchObject({
            method: 'POST',
            credentials: 'omit',
            keepalive: true,
            referrerPolicy: 'no-referrer',
            headers: { 'Content-Type': 'application/json' },
        })
        const [body] = bodies()
        expectAllowed(body)
        expect(body.payload).not.toHaveProperty('name')
        expect(body.payload).toMatchObject({ url: '/erangel', title: 'Erangel map' })
    })

    it('sends each event once with exactly the allowed shape', () => {
        const s = make()
        s.start(PAGE)
        for (const [name, data] of Object.entries(SAMPLES)) s.track(name, data)

        const events = bodies().slice(1)
        expect(events.map((b) => b.payload.name)).toEqual(Object.keys(SAMPLES))
        events.forEach((b, i) => {
            expectAllowed(b)
            expect(b.payload.data).toEqual(Object.values(SAMPLES)[i])
        })
    })

    it('drops events and details outside the list', () => {
        const s = make()
        s.start(PAGE)
        s.track('search', { q: 'pochinki' })
        s.track('=cmd', {})
        s.track('map', { map: 'taego' })
        s.track('map', { map: 'taego', via: 'key', file: 'notes.txt' })
        s.track('map', { map: 'Pochinki school', via: 'key' })
        s.track('about', { page: 'home', error: 'TypeError: x is undefined' })
        s.track('hide', { seconds: 10, mode: 'browser' })
        s.track('toString', {})
        s.track('install', null)

        expect(fetchFn).toHaveBeenCalledTimes(1)
    })

    it('sends nothing before the app is ready', () => {
        const s = make()
        s.track('map', SAMPLES.map)
        expect(fetchFn).not.toHaveBeenCalled()
    })

    it('keeps only the origin of the referrer and never the query or fragment of the page', () => {
        vi.spyOn(document, 'referrer', 'get').mockReturnValue('https://www.google.com/search?q=pubg+secret+rooms#top')
        const s = make()
        s.start({ path: '/erangel', title: 'Erangel map' })
        const [body] = bodies()
        expect(body.payload.referrer).toBe('https://www.google.com')
        expect(fetchFn.mock.calls[0][1].body).not.toMatch(/search|secret|q=|#/)
    })

    it('sends no referrer that is not a web address', () => {
        vi.spyOn(document, 'referrer', 'get').mockReturnValue('android-app://com.example/path')
        make().start(PAGE)
        expect(bodies()[0].payload.referrer).toBe('')
    })

    it('carries the address of the map shown, without sending for the change itself', () => {
        const s = make()
        s.start(PAGE)
        s.at({ path: '/taego', title: 'Taego map' })
        expect(fetchFn).toHaveBeenCalledTimes(1)
        s.track('explore', { map: 'taego' })
        expect(bodies()[1].payload).toMatchObject({ url: '/taego', title: 'Taego map' })
    })

    it('sends the rounded foreground time each time the page is hidden', () => {
        const s = make()
        s.start(PAGE)
        clock += 64_000
        setVisibility('hidden')
        clock += 600_000 // in the background: not counted
        setVisibility('visible')
        clock += 31_000
        setVisibility('hidden')

        const hides = bodies().slice(1)
        expect(hides.map((b) => b.payload.name)).toEqual(['hide', 'hide'])
        hides.forEach(expectAllowed)
        expect(hides.map((b) => b.payload.data)).toEqual([
            { seconds: 60, mode: 'browser' },
            { seconds: 100, mode: 'browser' },
        ])
    })

    it('counts no foreground time for a page that opened in the background', () => {
        Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
        const s = make()
        s.start(PAGE)
        clock += 300_000
        setVisibility('visible')
        clock += 12_000
        setVisibility('hidden')
        expect(bodies()[1].payload.data).toEqual({ seconds: 10, mode: 'browser' })
    })

    it('rounds to ten seconds, never below zero or above a day', () => {
        expect(roundSeconds(4_999)).toBe(0)
        expect(roundSeconds(5_000)).toBe(10)
        expect(roundSeconds(-1)).toBe(0)
        expect(roundSeconds(1e12)).toBe(86_400)
    })

    it('sends the visit token back on later requests and keeps it in memory only', async () => {
        const s = make()
        s.start(PAGE)
        await flush()
        s.track('dev', { state: 'on' })

        expect(fetchFn.mock.calls[0][1].headers).not.toHaveProperty('x-umami-cache')
        expect(fetchFn.mock.calls[1][1].headers['x-umami-cache']).toBe('tok.en')
        expect(localStorage.length).toBe(0)
    })

    it('ignores a token that could not be a header value', async () => {
        fetchFn = vi.fn(async () => okResponse('bad\r\nheader: x'))
        const s = make()
        s.start(PAGE)
        await flush()
        s.track('dev', { state: 'on' })
        expect(fetchFn.mock.calls[1][1].headers).not.toHaveProperty('x-umami-cache')
    })

    it('caps what one page load can send', () => {
        const s = make()
        s.start(PAGE)
        for (let i = 0; i < 50; i++) s.track('layer', { layer: 'grid', state: i % 2 ? 'on' : 'off', via: 'key' })
        expect(fetchFn).toHaveBeenCalledTimes(1 + MAX_ACTIONS)

        // leaving the page still fits, up to the total
        for (let i = 0; i < 50; i++) {
            clock += 1000
            setVisibility('hidden')
            setVisibility('visible')
        }
        expect(fetchFn).toHaveBeenCalledTimes(MAX_REQUESTS)
        expect(MAX_REQUESTS).toBeLessThan(20)
    })

    it('keeps every request far under the route limit of 16 KiB', () => {
        const s = make()
        s.start(PAGE)
        for (const [name, data] of Object.entries(SAMPLES)) s.track(name, data)
        for (const [, init] of fetchFn.mock.calls) expect(new Blob([init.body]).size).toBeLessThan(1024)
    })

    describe('a no', () => {
        const nos = {
            'Do Not Track': () => vi.stubGlobal('navigator', { ...navigator, doNotTrack: '1', language: 'en' }),
            'Global Privacy Control': () =>
                vi.stubGlobal('navigator', { ...navigator, globalPrivacyControl: true, language: 'en' }),
            "localStorage['umami.disabled']": () => localStorage.setItem('umami.disabled', '1'),
            'a storage the browser refuses': () =>
                vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
                    throw new DOMException('denied', 'SecurityError')
                }),
        }

        it('is not assumed: a browser that says nothing is counted', () => {
            expect(optedOut()).toBe(false)
        })

        for (const [what, say] of Object.entries(nos)) {
            it(`${what} silences it`, () => {
                say()
                expect(optedOut()).toBe(true)
                const s = make()
                s.start(PAGE)
                s.track('map', SAMPLES.map)
                setVisibility('hidden')
                expect(fetchFn).not.toHaveBeenCalled()
            })
        }

        it('given in the middle of a visit stops what follows', () => {
            const s = make()
            s.start(PAGE)
            localStorage.setItem('umami.disabled', 'true')
            s.track('map', SAMPLES.map)
            setVisibility('hidden')
            expect(fetchFn).toHaveBeenCalledTimes(1)
        })
    })

    describe('a failing endpoint', () => {
        const failures = {
            'a rejected request': () => Promise.reject(new TypeError('Failed to fetch')),
            'a 429': async () => ({ ok: false, status: 429, json: async () => ({}) }),
            'a reply that is not JSON': async () => ({ ok: true, json: () => Promise.reject(new SyntaxError('x')) }),
            'a fetch that throws at once': () => {
                throw new TypeError('blocked')
            },
        }

        for (const [what, fail] of Object.entries(failures)) {
            it(`${what} is silent and never retried`, async () => {
                const errors = vi.spyOn(console, 'error')
                fetchFn = vi.fn(fail)
                const s = make()
                expect(() => s.start(PAGE)).not.toThrow()
                await flush()
                expect(() => s.track('dev', { state: 'on' })).not.toThrow()
                await flush()
                expect(fetchFn).toHaveBeenCalledTimes(2)
                expect(fetchFn.mock.calls[1][1].headers).not.toHaveProperty('x-umami-cache')
                expect(errors).not.toHaveBeenCalled()
            })
        }

        it('does not wait for the reply', () => {
            fetchFn = vi.fn(() => new Promise(() => {}))
            const s = make()
            s.start(PAGE)
            s.track('dev', { state: 'on' })
            expect(fetchFn).toHaveBeenCalledTimes(2)
        })
    })
})
