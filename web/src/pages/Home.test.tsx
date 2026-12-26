import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { MemoryRouter, Route } from '@solidjs/router'
import { Home } from './Home'

beforeEach(() => {
  vi.stubGlobal('confirm', () => true)
  vi.stubGlobal(
    'fetch',
    vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === 'DELETE'
        ? new Response(JSON.stringify({ error: 'blocked by server' }), { status: 403 })
        : new Response(
            JSON.stringify({
              mappings: [{ id: 'x', name: 'Console A', sourcePaths: ['/s'], destPath: '/d' }],
            }),
            { status: 200 },
          ),
    ),
  )
})

afterEach(() => vi.unstubAllGlobals())

it('shows why a delete failed', async () => {
  render(() => (
    <MemoryRouter>
      <Route path="/" component={Home} />
    </MemoryRouter>
  ))
  fireEvent.click(await screen.findByText(/DEL/))
  expect(await screen.findByText(/blocked by server/)).toBeInTheDocument()
})
