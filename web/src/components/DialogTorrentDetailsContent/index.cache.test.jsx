/* eslint-disable testing-library/no-unnecessary-act -- These tests render with ReactDOM, which requires act. */
import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import axios from 'axios'
import { QueryClient, QueryClientProvider } from 'react-query'
import { ThemeProvider } from 'styled-components'
import { cacheHost } from 'utils/Hosts'
import getStyledComponentsTheme from 'style/getStyledComponentsTheme'
import { WORKING } from 'torrentStates'

import DialogTorrentDetailsContent from './index'

jest.mock('axios', () => ({ post: jest.fn() }))
jest.mock('i18n', () => ({ t: key => key }))
jest.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key, values) => {
      if (values?.position) return `${key} ${values.position}`
      if (values?.capacity) return `${key} ${values.used} / ${values.capacity}`
      if (values?.size) return `${key} ${values.size}`
      return key
    },
    i18n: { language: 'ru' },
  }),
}))
jest.mock('components/App', () => ({
  DarkModeContext: jest.requireActual('react').createContext({ isDarkMode: false }),
}))
jest.mock('./customHooks', () => ({
  ...jest.requireActual('./customHooks'),
  useUpdateCache: () => ({ cache: mockCache, refreshCache: mockRefreshCache }),
  useGetSettings: () => ({ PreloadCache: 50 }),
}))
jest.mock('./TorrentCache', () => () => null)
jest.mock('./TorrentFunctions', () => () => null)
jest.mock('./Table', () => () => null)
jest.mock('./DetailedView', () => () => null)

const torrent = {
  hash: 'test-hash',
  title: 'Sample',
  name: 'Sample',
  stat: WORKING,
  file_stats: [
    { id: 21, path: 'Sample/notes.txt', length: 10 },
    { id: 22, path: 'Sample/other.txt', length: 10 },
    { id: 23, path: 'Sample/readme.txt', length: 10 },
  ],
}

let container
let queryClient
let mockCache
const mockRefreshCache = jest.fn()

const render = (theme = 'light', torrentData = torrent) =>
  act(() => {
    ReactDOM.render(
      <QueryClientProvider client={queryClient}>
        <ThemeProvider theme={getStyledComponentsTheme(theme)}>
          <DialogTorrentDetailsContent torrent={torrentData} closeDialog={jest.fn()} />
        </ThemeProvider>
      </QueryClientProvider>,
      container,
    )
  })

const button = (text, root = container) => [...root.querySelectorAll('button')].find(el => el.textContent === text)
const fileCacheButton = root => root.querySelector('button[data-cache-index]')
const click = element =>
  act(async () => {
    Simulate.click(element)
  })

beforeEach(() => {
  mockCache = { Capacity: 64 * 1024 * 1024, Filled: 0 }
  queryClient = new QueryClient()
  axios.post.mockReset().mockResolvedValue({})
  mockRefreshCache.mockReset().mockResolvedValue(undefined)
  container = document.createElement('div')
  document.body.appendChild(container)
})

afterEach(() => {
  act(() => {
    ReactDOM.unmountComponentAtNode(container)
  })
  queryClient.clear()
  container.remove()
  jest.useRealTimers()
})

test('the torrent-level button starts caching without a file index', async () => {
  render()
  await click(button('CacheTorrent.button'))
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), { action: 'preload', hash: torrent.hash })
})

test('the all-files tree can cache a non-playable file by ID', async () => {
  render()
  await click(button('AllFiles'))

  const [directory, file] = container.querySelectorAll('[role="treeitem"]')
  expect(fileCacheButton(directory)).toBeNull()
  await click(fileCacheButton(file))
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), { action: 'preload', hash: torrent.hash, index: 21 })
})

test('the all-files tree shows localized progress from the cache poll for a non-playable file', async () => {
  render()
  await click(button('AllFiles'))

  const percent = new Intl.NumberFormat('ru', { style: 'percent' })
  const cacheButton = () => container.querySelector('button[data-cache-index="21"]')
  expect(cacheButton().querySelector('.file-cache-percent').textContent).toBe(percent.format(0))

  mockCache = { ...mockCache, ManualFileBytes: { 21: 4 }, ManualCache: { Running: true, RunningIndex: 21 } }
  render('dark')
  expect(cacheButton().disabled).toBe(true)
  expect(getComputedStyle(cacheButton()).color).toBe('rgba(255, 255, 255, 0.9)')
  expect(getComputedStyle(cacheButton()).backgroundColor).toBe('rgb(50, 54, 55)')
  expect(cacheButton().querySelector('.file-cache-percent').textContent).toBe(percent.format(0.4))
  expect(cacheButton().style.getPropertyValue('--file-cache-fill')).toBe('0.4')

  mockCache = { Capacity: mockCache.Capacity, Filled: 0, ManualFileBytes: { 21: 10 } }
  render()
  expect(cacheButton().disabled).toBe(false)
  expect(cacheButton().querySelector('.file-cache-percent').textContent).toBe(percent.format(1))
  expect(cacheButton().title).toBe(`CacheTorrent.cachedFile · ${percent.format(1)}`)
  expect(cacheButton().getAttribute('aria-label')).toBe(cacheButton().title)

  mockCache = { Capacity: mockCache.Capacity, Filled: 0 }
  render()
  expect(cacheButton().querySelector('.file-cache-percent').textContent).toBe(percent.format(0))
  expect(cacheButton().title).toBe(`CacheTorrent.button · ${percent.format(0)}`)
})

test('independent requests stay pending until their own response and follow the server queue', async () => {
  const replies = new Map()
  axios.post.mockImplementation((_, request) =>
    request.action === 'preload'
      ? new Promise(resolve => {
          replies.set(request.index ?? 0, resolve)
        })
      : Promise.resolve({}),
  )

  render()
  await click(button('AllFiles'))
  const task = index => container.querySelector(`button[data-cache-index="${index}"]`)

  await click(task(21))
  expect(task(21).textContent).toContain('CacheTorrent.submitting')
  expect(task(22).disabled).toBe(false)
  expect(task(0).disabled).toBe(false)
  await click(task(22))
  await click(task(0))
  expect(task(21).disabled).toBe(true)
  expect(task(22).disabled).toBe(true)
  expect(task(0).disabled).toBe(true)
  expect(task(23).disabled).toBe(false)
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), { action: 'preload', hash: torrent.hash })

  mockCache = { ...mockCache, ManualCache: { Running: true, RunningIndex: 21, Queued: { 0: 2, 22: 1 } } }
  await act(async () => replies.get(0)({}))
  expect(task(21).textContent).toContain('CacheTorrent.running')
  expect(task(22).textContent).toContain('CacheTorrent.queued 1')
  expect(task(0).textContent).toBe('CacheTorrent.running')
  expect(task(23).disabled).toBe(false)

  await act(async () => replies.get(22)({}))
  await act(async () => replies.get(21)({}))
  expect(mockRefreshCache).toHaveBeenCalledTimes(3)

  mockCache = { ...mockCache, ManualCache: { Running: true, RunningIndex: 22, Queued: { 0: 1 } } }
  render()
  expect(task(21).disabled).toBe(false)
  expect(task(22).textContent).toContain('CacheTorrent.running')
  expect(task(0).textContent).toBe('CacheTorrent.running')

  mockCache = { ...mockCache, ManualCache: { Running: true, RunningIndex: 0 } }
  render()
  expect(task(22).disabled).toBe(false)
  expect(task(0).textContent).toBe('CacheTorrent.running')
})

test('a late poll cannot restore a queue snapshot replaced by a newer refresh', async () => {
  jest.useFakeTimers()
  const replies = []
  axios.post.mockImplementation(
    () =>
      new Promise(resolve => {
        replies.push(resolve)
      }),
  )

  const { useUpdateCache: useActualCache } = jest.requireActual('./customHooks')
  let refresh
  const ReadQueue = () => {
    const { cache, refreshCache } = useActualCache(torrent.hash)
    refresh = refreshCache
    return <span>{cache.ManualCache?.RunningIndex}</span>
  }
  act(() => {
    ReactDOM.render(<ReadQueue />, container)
    jest.advanceTimersByTime(100)
  })
  act(() => {
    jest.advanceTimersByTime(400)
  })
  expect(replies).toHaveLength(1)

  const newer = refresh()
  await act(async () => {
    replies[1]({ data: { ManualCache: { RunningIndex: 22 } } })
    await newer
  })
  expect(container.textContent).toBe('22')

  await act(async () => {
    replies[0]({ data: { ManualCache: { RunningIndex: 21 } } })
  })
  expect(container.textContent).toBe('22')
})

test('clearing an active disk cache requires confirmation', async () => {
  mockCache.ManualCache = { Running: true, Cached: 10 }
  render()
  const clear = button('CacheTorrent.clear')
  const request = [cacheHost(), { action: 'clear', hash: torrent.hash }]
  expect(clear.disabled).toBe(false)

  await click(clear)
  expect(axios.post).not.toHaveBeenCalledWith(...request)
  await click(button('Cancel', document.querySelector('[role="dialog"]')))
  expect(axios.post).not.toHaveBeenCalledWith(...request)

  await click(clear)
  await click(button('OK', document.querySelector('[role="dialog"]')))
  expect(axios.post).toHaveBeenCalledWith(...request)
})

test('the whole-torrent button follows file jobs and can add files not yet queued', async () => {
  mockCache.ManualCache = { Running: true, RunningIndex: 21, Queued: { 22: 1 } }
  render()
  const whole = () => container.querySelector('button[data-cache-index="0"]')
  expect(whole().textContent).toBe('CacheTorrent.running')
  expect(whole().disabled).toBe(false)
  await click(whole())
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), { action: 'preload', hash: torrent.hash })

  mockCache = {
    ...mockCache,
    ManualFileBytes: { 21: 10 },
    ManualCache: { Running: true, RunningIndex: 22, Queued: { 23: 1 } },
  }
  render()
  expect(whole().disabled).toBe(true)
  expect(whole().textContent).toBe('CacheTorrent.running')
})

test('all-files queue arrows move only waiting jobs and track refreshed positions', async () => {
  mockCache.ManualCache = { Running: true, RunningIndex: 22, Queued: { 21: 2, 23: 1 } }
  render()
  await click(button('AllFiles'))
  const row = id => container.querySelector(`button[data-cache-index="${id}"]`).closest('[role="treeitem"]')
  const arrow = (id, direction) => row(id).querySelector(`button[data-cache-move="${direction}"]`)
  expect(arrow(23, 'up').disabled).toBe(true)
  expect(arrow(21, 'up').disabled).toBe(false)
  expect(arrow(22, 'up')).toBeNull()

  await click(arrow(21, 'up'))
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), {
    action: 'move',
    hash: torrent.hash,
    index: 21,
    direction: 'up',
  })
  await click(arrow(23, 'down'))
  expect(axios.post).toHaveBeenCalledWith(cacheHost(), {
    action: 'move',
    hash: torrent.hash,
    index: 23,
    direction: 'down',
  })
  mockCache.ManualCache = { Running: true, RunningIndex: 22, Queued: { 21: 1, 23: 2 } }
  render()
  expect(arrow(21, 'up').disabled).toBe(true)
  expect(arrow(23, 'up').disabled).toBe(false)
})

test('the card explains capacity, oversize selections and observed eviction', async () => {
  mockCache.ManualCache = { Capacity: 16, Used: 10, Evicted: 4 }
  const largeTorrent = {
    ...torrent,
    torrent_size: 100,
    file_stats: [{ id: 21, path: 'Sample/large.txt', length: 20 }],
  }
  render('light', largeTorrent)
  expect(container.textContent).toContain('CacheTorrent.storageUsage 10 B / 16 B')
  expect(container.textContent).toContain('CacheTorrent.evictionPolicy')
  expect(container.textContent).toContain('CacheTorrent.torrentTooLarge')
  expect(container.textContent).toContain('CacheTorrent.evicted 4 B')

  await click(button('AllFiles'))
  const file = () => container.querySelector('button[data-cache-index="21"]')
  expect(file().title).toContain('CacheTorrent.fileTooLarge')
  await click(file())
  expect(container.textContent).toContain('CacheTorrent.selectionTooLarge')
  mockCache.ManualFileBytes = { 21: 10 }
  render('light', largeTorrent)
  expect(file().getAttribute('data-cache-state')).toBe('partial')
  expect(file().style.getPropertyValue('--file-cache-fill')).toBe('0.5')
  mockCache.ManualFileBytes = { 21: 4 }
  render('light', largeTorrent)
  expect(file().style.getPropertyValue('--file-cache-fill')).toBe('0.2')
})
