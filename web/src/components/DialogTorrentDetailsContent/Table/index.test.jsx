import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import Hls from 'hls.js'
import { QueryClient, QueryClientProvider } from 'react-query'
import { useGStreamerRuntime } from 'utils/GStreamer'
import { getTorrServerHost, setTorrServerHost } from 'utils/Hosts'

import Table from './index'

jest.mock('i18n', () => ({ t: key => key }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: key => key }) }))
jest.mock('hls.js', () => ({ isSupported: jest.fn(() => false) }))
jest.mock('utils/GStreamer', () => ({
  useGStreamerRuntime: jest.fn(() => ({})),
  shouldUseGStreamerPlayer: path => path.endsWith('.mkv'),
  gstreamerMasterUrl: (hash, id) => `/gst/${hash}/${id}/master.m3u8`,
  gstreamerHeartbeatUrl: hash => `/gst/${hash}/heartbeat`,
}))
jest.mock('utils/MediaBase', () => ({
  ...jest.requireActual('utils/MediaBase'),
  useExternalMediaBase: () => '',
}))
jest.mock('style/CustomMaterialUiStyles', () => ({
  StyledDialog: ({ open, children }) => (open ? <div role='dialog'>{children}</div> : null),
}))
jest.mock('components/TorrentCard/style', () => ({
  StyledButton: ({ children, onClick }) => (
    <button type='button' onClick={onClick}>
      {children}
    </button>
  ),
}))
jest.mock('./style', () => ({
  TableStyle: ({ children }) => <table data-layout='desktop'>{children}</table>,
  ShortTableWrapper: ({ children }) => <section data-layout='mobile'>{children}</section>,
  ShortTable: ({ children }) => <article>{children}</article>,
}))

let container
let openWindow
let queryClient
const originalHost = getTorrServerHost()
const files = [{ id: 17, path: 'Sample.mp4', length: 100 }]
function mountTable(playableFileList) {
  ReactDOM.render(
    <QueryClientProvider client={queryClient}>
      <Table hash='sample-hash' playableFileList={playableFileList} viewedFileList={[]} />
    </QueryClientProvider>,
    container,
  )
}
const render = (playableFileList = files) =>
  act(() => {
    mountTable(playableFileList)
  })
const layout = name => container.querySelector(`[data-layout="${name}"]`)
const button = (root, text) => Array.from(root.querySelectorAll('button')).find(el => el.textContent === text)
const click = element => act(() => Simulate.click(element))

beforeEach(() => {
  queryClient = new QueryClient()
  useGStreamerRuntime.mockReturnValue({})
  jest.useFakeTimers()
  localStorage.clear()
  container = document.createElement('div')
  document.body.appendChild(container)
  jest.spyOn(HTMLMediaElement.prototype, 'canPlayType').mockReturnValue('probably')
  jest.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  jest.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
  jest.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {})
  openWindow = jest.spyOn(window, 'open').mockImplementation(() => {})
  document.execCommand = jest.fn(() => true)
  global.fetch = jest.fn(() => Promise.resolve({ ok: true }))
})
afterEach(() => {
  act(() => {
    ReactDOM.unmountComponentAtNode(container)
  })
  queryClient.clear()
  setTorrServerHost(originalHost)
  container.remove()
  jest.restoreAllMocks()
  jest.useRealTimers()
  delete document.execCommand
  delete global.fetch
})

test.each(['desktop', 'mobile'])(
  '%s MP4 uses the shared player, closes inline and preserves direct/copy/external actions',
  name => {
    localStorage.setItem('isVlcUsed', 'true')
    render()
    const root = layout(name)
    const play = button(root, 'Play')
    expect(play).toBeDefined()
    const open = button(root, 'OpenLink').closest('a')
    expect(open.target).toBe('_blank')
    expect(open.getAttribute('href')).toContain('index=17&play')
    expect(root.querySelector('a[href^="vlc://"]')).not.toBeNull()
    click(button(root, 'CopyLink'))
    expect(document.execCommand).toHaveBeenCalledWith('copy')
    click(play)
    expect(root.querySelector('[role="dialog"] video').getAttribute('src')).toContain('Sample.mp4')
    expect(root.querySelector('[role="dialog"] video').getAttribute('src')).toContain('index=17')
    expect(openWindow).not.toHaveBeenCalled()
    // The shared player's header close button returns to the same file card/table row.
    click(root.querySelector('[role="dialog"] button'))
    expect(root.querySelector('[role="dialog"]')).toBeNull()
    expect(button(root, 'Play')).toBeDefined()
    expect(button(root, 'OpenLink')).toBeDefined()
    click(button(root, 'Preload'))
    expect(global.fetch).toHaveBeenCalledWith(expect.stringContaining('index=17&preload'))
  },
)

test.each(['desktop', 'mobile'])('%s HLS still uses the shared native HLS player and heartbeat', name => {
  render([{ id: 3, path: 'Sample.mkv', length: 100 }])
  const root = layout(name)
  expect(button(root, 'Play')).toBeDefined()
  click(button(root, 'Play'))
  expect(root.querySelector('video').getAttribute('src')).toBe('/gst/sample-hash/3/master.m3u8')
  expect(Hls.isSupported).toHaveBeenCalled()
  act(() => {
    jest.advanceTimersByTime(30000)
  })
  expect(global.fetch).toHaveBeenCalledWith('/gst/sample-hash/heartbeat', { cache: 'no-store' })
  click(root.querySelector('[role="dialog"] button'))
  expect(root.querySelector('[role="dialog"]')).toBeNull()
  global.fetch.mockClear()
  act(() => {
    jest.advanceTimersByTime(30000)
  })
  expect(global.fetch).not.toHaveBeenCalled()
})

test.each(['desktop', 'mobile'])('%s unsupported media retains Open/Copy/VLC fallback', name => {
  HTMLMediaElement.prototype.canPlayType.mockReturnValue('')
  localStorage.setItem('isVlcUsed', 'true')
  render()
  const root = layout(name)
  expect(button(root, 'Play')).toBeUndefined()
  expect(button(root, 'OpenLink').closest('a').getAttribute('href')).toContain('index=17&play')
  expect(button(root, 'CopyLink')).toBeDefined()
  expect(root.querySelector('a[href^="vlc://"]')).not.toBeNull()
})

test('profile menu is opt-in, available in both layouts and idle until opened', () => {
  render()
  expect(button(layout('desktop'), 'Quality.Choose')).toBeUndefined()
  useGStreamerRuntime.mockReturnValue({ built_in: true, profiles_enabled: true })
  render([...files, { ...files[0], id: 18 }])
  for (const name of ['mobile', 'desktop']) {
    expect(button(layout(name), 'CopyLink')).toBeDefined()
    expect(button(layout(name), 'Quality.Choose')).toBeDefined()
  }
  expect(global.fetch).not.toHaveBeenCalled()
})

const profileResponse = {
  profiles: [
    { id: 'avc-720-v1', codec: 'avc', width: 1280, height: 720, fps: '30/1', video_kbps: 2500 },
    { id: 'avc-480-v1', codec: 'avc', width: 854, height: 480, fps: '30/1', video_kbps: 1000 },
  ],
  audio: [0, 1],
  auth_required: false,
}

test.each([
  ['desktop', ''],
  ['mobile', '/torrents-proxy'],
])('%s opens one profile list, copies the chosen URL and keeps the original', async (name, prefix) => {
  jest.useRealTimers()
  setTorrServerHost(`https://example.org${prefix}`)
  useGStreamerRuntime.mockReturnValue({ built_in: true, profiles_enabled: true })
  global.fetch.mockResolvedValue({ ok: true, json: async () => profileResponse })
  const copied = []
  document.execCommand.mockImplementation(() => {
    copied.push(window.getSelection().toString())
    return true
  })
  render([...files, { ...files[0], id: 18 }])
  const profileRequests = () => global.fetch.mock.calls.filter(([url]) => url.includes('/profiles?'))
  expect(profileRequests()).toHaveLength(0)
  const root = layout(name)
  click(button(root, 'CopyLink'))
  expect(copied).toEqual([`https://example.org${prefix}/stream/Sample.mp4?link=sample-hash&index=17&play`])

  const choose = button(root, 'Quality.Choose')
  choose.focus()
  await act(async () => {
    choose.click()
  })
  expect(profileRequests().map(([url]) => url)).toEqual([
    `https://example.org${prefix}/gst/sample-hash/profiles?index=17`,
  ])
  const dialog = document.querySelector('[role="dialog"]')
  const audio = dialog.querySelector('select')
  expect(Array.from(audio.labels, label => label.textContent)).toContain('Quality.Audio')
  act(() => {
    audio.value = '1'
    Simulate.change(audio)
  })
  const profile = Array.from(dialog.querySelectorAll('button')).find(el => el.textContent.includes('720p'))
  click(profile)
  expect(copied).toEqual([
    `https://example.org${prefix}/stream/Sample.mp4?link=sample-hash&index=17&play`,
    `https://example.org${prefix}/gst/sample-hash/master.m3u8?index=17&audio=1&profile=avc-720-v1`,
  ])
  expect(global.fetch).toHaveBeenCalledTimes(1)
  act(() => Simulate.keyDown(profile, { key: 'Escape' }))
  expect(document.querySelector('[role="dialog"]')).toBeNull()
  expect(document.activeElement).toBe(choose)
})

test('quality links use track IDs, preserve unlabelled tracks and distinguish identical titles', async () => {
  jest.useRealTimers()
  useGStreamerRuntime.mockReturnValue({ built_in: true, profiles_enabled: true })
  global.fetch.mockResolvedValue({
    ok: true,
    json: async () => ({
      ...profileResponse,
      audio: [2, 4, 7, 8],
      audio_tracks: [
        { index: 4, title: 'Original', language: 'en' },
        { index: 2, title: 'Дубляж', language: 'ru' },
        { index: 7, title: 'Original', language: 'en' },
      ],
    }),
  })
  const copied = []
  document.execCommand.mockImplementation(() => {
    copied.push(window.getSelection().toString())
    return true
  })
  render()
  await act(async () => {
    button(layout('mobile'), 'Quality.Choose').click()
  })
  const dialog = document.querySelector('[role="dialog"]')
  const audio = dialog.querySelector('select')
  const names = Array.from(audio.options, o => o.textContent)
  expect(names[0]).toMatch(/Дубляж/)
  expect(names[1]).toContain('Original')
  expect(names[1]).not.toBe(names[2])
  expect(names[3]).toContain('9')
  expect(dialog.textContent).toContain('Quality.OriginalHint')
  const profile = Array.from(dialog.querySelectorAll('button')).find(el => el.textContent.includes('720p'))
  click(profile)
  expect(copied[0]).toContain('audio=2&')
  expect(profile.querySelector('svg')).toBeTruthy()
  expect(dialog.querySelector('[role="status"]').textContent).toContain('Quality.Copied')
  act(() => {
    audio.value = '7'
    Simulate.change(audio)
  })
  expect(dialog.querySelector('[role="status"]').textContent).toBe('')
  click(profile)
  expect(copied[1]).toContain('audio=7&')
  expect(global.fetch).toHaveBeenCalledTimes(1)
})

test('failed clipboard access exposes the selected profile link without reporting success', async () => {
  jest.useRealTimers()
  setTorrServerHost('https://example.org')
  useGStreamerRuntime.mockReturnValue({ built_in: true, profiles_enabled: true })
  global.fetch.mockResolvedValue({ ok: true, json: async () => profileResponse })
  document.execCommand.mockReturnValue(false)
  jest.spyOn(window, 'prompt').mockReturnValue(null)
  render()
  await act(async () => {
    button(layout('desktop'), 'Quality.Choose').click()
  })
  const dialog = document.querySelector('[role="dialog"]')
  click(Array.from(dialog.querySelectorAll('button')).find(el => el.textContent.includes('480p')))
  const field = dialog.querySelector('input[readonly]')
  expect(Array.from(field.labels, label => label.textContent)).toContain('Quality.Manual')
  expect(field.value).toBe('https://example.org/gst/sample-hash/master.m3u8?index=17&audio=0&profile=avc-480-v1')
  expect(field.selectionStart).toBe(0)
  expect(field.selectionEnd).toBe(field.value.length)
  expect(dialog.textContent).not.toContain('Quality.Copied')
})
