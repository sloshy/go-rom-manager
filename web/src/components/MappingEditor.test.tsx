import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { Route, Router } from '@solidjs/router'
import { MappingEditor } from './MappingEditor'
import { editor } from '../stores/editor'
import type { MappingDetail } from '../api/client'

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })

function stubServer(kept: string[], blocked = '', replaced: string[] = []) {
  const file = 'Example Game 1 (USA).zip'
  const detail: MappingDetail = {
    mapping: {
      id: 'x',
      name: 'test',
      sourcePaths: ['/s'],
      primarySource: '',
      destPath: '/d',
      manualGroups: {},
      allowedExtensions: [],
      extractArchives: false,
    },
    blocked,
    sources: [{ path: '/s', files: [file], groups: [{ prefix: 'Example Game 1', files: [file] }] }],
    // Another file in the destination, so the only game is unselected.
    destFiles: ['notes.txt'],
    effectivePreferences: [],
    effectiveLowPriorityTags: [],
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) =>
      json(url.endsWith('/sync') ? { copied: [file], deleted: [], kept, replaced } : detail),
    ),
  )
}

async function selectAndSync() {
  render(() => (
    <Router>
      <Route path="*" component={() => <MappingEditor id="x" />} />
    </Router>
  ))
  await screen.findByText('SYNC')
  editor.toggleFile('Example Game 1 (USA).zip')
  fireEvent.click(screen.getByText('SYNC'))
  await vi.waitFor(() =>
    expect(vi.mocked(fetch).mock.calls.some(([u]) => String(u).endsWith('/sync'))).toBe(true),
  )
  await screen.findByText('SYNC')
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('MappingEditor sync result', () => {
  it('lists files the sync refused to overwrite', async () => {
    stubServer(['notes.txt', 'Other.bin'])
    await selectAndSync()
    expect((await screen.findByText(/not overwritten/)).textContent).toContain(
      'notes.txt, Other.bin',
    )
  })

  it('lists files replaced by another version', async () => {
    stubServer([], '', ['rom.bin'])
    await selectAndSync()
    expect(await screen.findByText(/Replaced files from another version: rom.bin/)).toBeVisible()
  })

  it('shows no notice when nothing was kept', async () => {
    stubServer([])
    await selectAndSync()
    expect(screen.queryByText(/not overwritten/)).toBeNull()
    expect(screen.queryByText(/Replaced files/)).toBeNull()
  })
})

describe('MappingEditor with a blocked mapping', () => {
  it('shows the reason and a way to fix it instead of the editor', async () => {
    stubServer([], 'destination folder "/d" is off limits')
    render(() => (
      <Router>
        <Route path="*" component={() => <MappingEditor id="x" />} />
      </Router>
    ))
    expect(await screen.findByText(/"\/d" is off limits/)).toBeInTheDocument()
    expect(screen.getByText("this mapping's settings")).toHaveAttribute(
      'href',
      '/mapping/x/settings',
    )
    expect(screen.queryByText('SYNC')).toBeNull()
  })
})

describe('MappingEditor when loading fails', () => {
  it('shows the error, not the mapping viewed before', async () => {
    stubServer([], 'off limits')
    const show = (id: string) =>
      render(() => (
        <Router>
          <Route path="*" component={() => <MappingEditor id={id} />} />
        </Router>
      ))
    show('x')
    await screen.findByText(/off limits/)
    cleanup()
    vi.stubGlobal(
      'fetch',
      vi.fn(
        async () => new Response(JSON.stringify({ error: 'mapping not found' }), { status: 404 }),
      ),
    )
    show('y')
    expect(await screen.findByText(/mapping not found/)).toBeInTheDocument()
    expect(screen.queryByText(/off limits/)).toBeNull()
  })
})
