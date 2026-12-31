import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { Route, Router } from '@solidjs/router'
import { MappingEditor } from './MappingEditor'
import { editor } from '../stores/editor'
import type { MappingDetail } from '../api/client'

const json = (body: unknown) =>
  new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })

function stubServer(kept: string[]) {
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
    sources: [{ path: '/s', files: [file], groups: [{ prefix: 'Example Game 1', files: [file] }] }],
    // Another file in the destination, so the only game is unselected.
    destFiles: ['notes.txt'],
    effectivePreferences: [],
    effectiveLowPriorityTags: [],
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) =>
      json(url.endsWith('/sync') ? { copied: [file], deleted: [], kept } : detail),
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
    expect((await screen.findByText(/it kept the ones/)).textContent).toContain(
      'notes.txt, Other.bin',
    )
  })

  it('shows no notice when nothing was kept', async () => {
    stubServer([])
    await selectAndSync()
    expect(screen.queryByText(/it kept the ones/)).toBeNull()
  })
})
