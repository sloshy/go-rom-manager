import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { MemoryRouter, Route, createMemoryHistory } from '@solidjs/router'
import { MappingSettings } from './MappingSettings'

let saved: { url: string; body: Record<string, unknown> }[] = []

function open(dests: Record<string, string>, blocked: string) {
  saved = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const json = (body: unknown) =>
        new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })
      if (url.endsWith('/api/config')) return json({ sources: ['/s'], dests: ['/d', '/d2'] })
      if (url.endsWith('/api/settings')) return json({ preferences: [], lowPriorityTags: [] })
      if (url.includes('/api/browse')) return json({ path: '', entries: [] })
      const id = url.split('/').pop()!
      const mapping = {
        id,
        name: `Mapping ${id}`,
        sourcePaths: ['/s/a'],
        primarySource: '',
        destPath: dests[id],
        manualGroups: {},
        allowedExtensions: [],
        extractArchives: false,
      }
      if (init?.method === 'PUT') {
        const body = JSON.parse(init.body as string)
        saved.push({ url, body })
        return json({ ...mapping, ...body })
      }
      return json({ mapping, blocked, sources: [], destFiles: [] })
    }),
  )
  const history = createMemoryHistory()
  history.set({ value: '/mapping/a/settings' })
  render(() => (
    <MemoryRouter history={history}>
      <Route path="/mapping/:id/settings" component={MappingSettings} />
    </MemoryRouter>
  ))
  return history
}

const nameBox = () => screen.findByPlaceholderText(/SNES/) as Promise<HTMLInputElement>
const saveButton = () => screen.getAllByText('SAVE')[0]

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('MappingSettings with a destination that is not allowed', () => {
  it('does not swap in another destination unless asked', async () => {
    open({ a: '/old/sub' }, 'destination is off limits')
    const name = await nameBox()
    expect(screen.getByText(/destination is off limits/)).toBeInTheDocument()
    expect(screen.getByText('/old/sub')).toBeInTheDocument()
    expect(saveButton()).toBeDisabled()

    fireEvent.input(name, { target: { value: 'Renamed' } })
    fireEvent.click(saveButton())
    await vi.waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].body.destPath).toBe('/old/sub')
  })

  it('saves the destination the user picks and clears the notice', async () => {
    open({ a: '/old/sub' }, 'destination is off limits')
    await nameBox()
    fireEvent.click(screen.getByText('CHOOSE A NEW DESTINATION'))
    fireEvent.click(await screen.findByText('/d2'))
    fireEvent.click(saveButton())
    await vi.waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].body.destPath).toBe('/d2')
    await vi.waitFor(() => expect(screen.queryByText(/off limits/)).toBeNull())
  })
})

describe('MappingSettings', () => {
  it('starts clean for an allowed mapping', async () => {
    open({ a: '/d/sub' }, '')
    await nameBox()
    expect(screen.getByText('/d/sub')).toBeInTheDocument()
    expect(saveButton()).toBeDisabled()
  })

  it('reloads the form when moving straight to another mapping', async () => {
    const history = open({ a: '/d/a', b: '/d/b' }, '')
    expect((await nameBox()).value).toBe('Mapping a')
    history.set({ value: '/mapping/b/settings' })
    await vi.waitFor(async () => expect((await nameBox()).value).toBe('Mapping b'))
  })
})
