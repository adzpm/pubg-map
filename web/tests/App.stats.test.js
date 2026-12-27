import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import App from '@/App.vue'
import AppMapViewer from '@/components/AppMapViewer.vue'

vi.mock('@/composables/useLeafletMap', () => ({
    useLeafletMap: vi.fn(() => ({ map: { value: null } })),
}))

// the real counter, but as if on the published host and with a fake endpoint: nothing leaves the test
const counting = vi.hoisted(() => ({ fetchFn: null, current: null }))
vi.mock('@/lib/stats', async (importOriginal) => {
    const real = await importOriginal()
    const stats = Object.fromEntries(
        ['start', 'at', 'track', 'stop'].map((fn) => [fn, (...args) => counting.current[fn](...args)]),
    )
    return { ...real, stats }
})

const { createStats, STATS } = await import('@/lib/stats')

const sent = () => counting.fetchFn.mock.calls.map(([, init]) => JSON.parse(init.body).payload)
const events = () => sent().filter((p) => p.name)

const press = async (code) => {
    window.dispatchEvent(new KeyboardEvent('keydown', { code, bubbles: true }))
    await nextTick()
}

describe('App usage counting', () => {
    let wrapper

    beforeEach(() => {
        localStorage.clear()
        window.history.replaceState(null, '', '/erangel?debug=1#C4')
        document.head.innerHTML = '<meta name="description" content="" /><link rel="canonical" href="" />'
        counting.fetchFn = vi.fn(async () => ({ ok: true, json: async () => ({ cache: 'token' }) }))
        counting.current = createStats({ host: () => STATS.hostname, fetchFn: counting.fetchFn })
        wrapper = mount(App)
    })

    afterEach(() => {
        wrapper.unmount()
        counting.current.stop()
    })

    it('sends the page view once the app is mounted, with the map address and no query or fragment', () => {
        expect(sent()).toHaveLength(1)
        expect(sent()[0]).not.toHaveProperty('name')
        expect(sent()[0].url).toBe('/erangel')
        expect(JSON.stringify(sent())).not.toMatch(/debug|C4/)
    })

    it('counts a map picked in the list, by key and by Back', async () => {
        await wrapper
            .findAll('.maps a')
            .find((a) => a.find('.name').text() === 'Taego')
            .trigger('click')
        await press('Digit6')
        window.history.back()
        await new Promise((resolve) => window.addEventListener('popstate', resolve, { once: true }))
        await nextTick()

        expect(events().map((e) => e.data)).toEqual([
            { map: 'taego', via: 'list' },
            { map: 'miramar', via: 'key' },
            { map: 'taego', via: 'history' },
        ])
        expect(events().every((e) => e.name === 'map')).toBe(true)
    })

    it('counts Forward from the home page to the map shown last, as the list would', async () => {
        wrapper.unmount()
        window.history.replaceState(null, '', '/')
        wrapper = mount(App)
        const popped = () => new Promise((resolve) => window.addEventListener('popstate', resolve, { once: true }))

        await wrapper
            .findAll('.maps a')
            .find((a) => a.find('.name').text() === 'Taego')
            .trigger('click')
        window.history.back()
        await popped()
        window.history.forward()
        await popped()
        await nextTick()

        expect(events().map((e) => e.data)).toEqual([
            { map: 'taego', via: 'list' },
            { map: 'taego', via: 'history' },
        ])
    })

    it('does not count picking the map already shown', async () => {
        await press('Digit1')
        expect(events()).toEqual([])
    })

    it('counts layers switched in the window and by key', async () => {
        await wrapper
            .findAll('.toggles button')
            .find((b) => b.text().startsWith('Grid'))
            .trigger('click')
        await press('KeyR')

        expect(events()).toMatchObject([
            { name: 'layer', data: { layer: 'grid', state: 'off', via: 'window' } },
            { name: 'layer', data: { layer: 'secrets', state: 'off', via: 'key' } },
        ])
    })

    it('counts the first look closer at each map once', async () => {
        const viewer = wrapper.findComponent(AppMapViewer)
        viewer.vm.$emit('explore')
        viewer.vm.$emit('explore')
        await press('Digit3')
        viewer.vm.$emit('explore')

        expect(
            events()
                .filter((e) => e.name === 'explore')
                .map((e) => e.data),
        ).toEqual([{ map: 'erangel' }, { map: 'taego' }])
    })

    it('counts opening the About section, and dev mode', async () => {
        const details = wrapper.find('details.about')
        details.element.open = true
        await details.trigger('toggle')
        await press('KeyD')
        await press('KeyE')
        await press('KeyV')

        expect(events()).toMatchObject([
            { name: 'about', data: { page: 'map' } },
            // V of D-E-V is also the vehicles key
            { name: 'layer', data: { layer: 'vehicles', state: 'on', via: 'key' } },
            { name: 'dev', data: { state: 'on' } },
        ])
    })

    it('counts an install of the app', () => {
        window.dispatchEvent(new Event('appinstalled'))
        expect(events()).toMatchObject([{ name: 'install', data: {} }])
    })

    it('makes no request with the counter the site really uses, here on localhost', async () => {
        wrapper.unmount()
        counting.current.stop()
        const fetchSpy = vi.fn()
        vi.stubGlobal('fetch', fetchSpy)
        counting.current = createStats()
        wrapper = mount(App)
        await press('Digit3')
        await press('KeyG')
        expect(fetchSpy).not.toHaveBeenCalled()
        vi.unstubAllGlobals()
    })
})
