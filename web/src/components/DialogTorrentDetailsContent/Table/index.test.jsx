/* eslint-disable testing-library/no-unnecessary-act -- These tests render with ReactDOM, which requires act. */
import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import Hls from 'hls.js'
import { ThemeProvider } from 'styled-components'
import getStyledComponentsTheme from 'style/getStyledComponentsTheme'

import Table from './index'

jest.mock('i18n', () => ({ t: key => key }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: key => key, i18n: { language: 'en' } }) }))
jest.mock('hls.js', () => ({ isSupported: jest.fn(() => false) }))
jest.mock('utils/GStreamer', () => ({
  useGStreamerRuntime: () => ({}),
  shouldUseGStreamerPlayer: path => path.endsWith('.mkv'),
  gstreamerMasterUrl: (hash, id) => `/gst/${hash}/${id}/master.m3u8`,
  gstreamerHeartbeatUrl: hash => `/gst/${hash}/heartbeat`,
}))
jest.mock('utils/MediaBase', () => ({ useExternalMediaBase: () => '', externalLink: link => link }))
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
const files = [{ id: 17, path: 'Sample.mp4', length: 100 }]
const render = (playableFileList = files, onCacheFile = jest.fn(), cacheProps = {}) =>
  act(() => {
    ReactDOM.render(
      <ThemeProvider theme={getStyledComponentsTheme('dark')}>
        <Table
          hash='sample-hash'
          playableFileList={playableFileList}
          viewedFileList={[]}
          onCacheFile={onCacheFile}
          {...cacheProps}
        />
      </ThemeProvider>,
      container,
    )
  })
const layout = name => container.querySelector(`[data-layout="${name}"]`)
const button = (root, text) => Array.from(root.querySelectorAll('button')).find(el => el.textContent === text)
const cacheButtons = root => root.querySelectorAll('button[data-cache-index]')
const click = element => act(() => Simulate.click(element))

beforeEach(() => {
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
    const cacheFile = jest.fn()
    render(files, cacheFile)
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
    click(cacheButtons(root)[0])
    expect(cacheFile).toHaveBeenCalledWith(17)
  },
)

test.each(['desktop', 'mobile'])('%s file cache buttons show independent verified progress', name => {
  const fileList = [
    { id: 17, path: 'Sample.mp4', length: 1000 },
    { id: 18, path: 'Another.mp4', length: 2000 },
  ]
  const cacheFile = jest.fn()
  render(fileList, cacheFile, { manualFileBytes: { 17: 995 }, cacheLabels: { 17: 'Caching…' } })

  const [partial, untouched] = cacheButtons(layout(name))
  expect(partial.disabled).toBe(true)
  expect(partial.textContent).toContain('Caching…')
  expect(getComputedStyle(partial).color).toBe('rgba(255, 255, 255, 0.9)')
  expect(getComputedStyle(partial).backgroundColor).toBe('rgb(50, 54, 55)')
  expect(partial.querySelector('.file-cache-percent').textContent).toBe('99%')
  expect(partial.getAttribute('aria-label')).toBe('CacheTorrent.button · Caching… · 99%')
  expect(partial.style.getPropertyValue('--file-cache-fill')).toBe('0.995')
  expect(untouched.querySelector('.file-cache-percent').textContent).toBe('0%')
  expect(untouched.disabled).toBe(false)

  render(fileList, cacheFile, { manualFileBytes: { 17: 995 } })
  const [idlePartial] = cacheButtons(layout(name))
  expect(idlePartial.textContent).toContain('CacheTorrent.button')
  expect(idlePartial.title).toBe('CacheTorrent.button · 99%')

  render(fileList, cacheFile, { manualFileBytes: { 17: 1000 } })
  const [complete] = cacheButtons(layout(name))
  expect(complete.disabled).toBe(false)
  expect(complete.querySelector('.file-cache-percent').textContent).toBe('100%')
  expect(complete.textContent).toContain('CacheTorrent.cachedFile')
  expect(complete.title).toBe('CacheTorrent.cachedFile · 100%')
  expect(complete.getAttribute('aria-label')).toBe(complete.title)
  expect(complete.style.getPropertyValue('--file-cache-fill')).toBe('1')

  render(fileList, cacheFile, { manualFileBytes: { 17: 1000 }, cacheLabels: { 17: 'Queued · 1' } })
  const [queued] = cacheButtons(layout(name))
  expect(queued.disabled).toBe(true)
  expect(queued.textContent).toContain('Queued · 1')
  expect(queued.textContent).not.toContain('CacheTorrent.cachedFile')
  expect(queued.getAttribute('aria-label')).toBe('CacheTorrent.cachedFile · Queued · 1 · 100%')
})

test.each(['desktop', 'mobile'])('%s queued file exposes independent up/down controls', name => {
  const moveFile = jest.fn()
  render(files, jest.fn(), {
    cacheLabels: { 17: 'Queued · 2' },
    queuedCachePositions: { 17: 2 },
    onMoveFile: moveFile,
  })
  const root = layout(name)
  click(root.querySelector('[data-cache-move="up"]'))
  expect(moveFile).toHaveBeenCalledWith(17, 'up')
  click(root.querySelector('[data-cache-move="down"]'))
  expect(moveFile).toHaveBeenCalledWith(17, 'down')

  render(files, jest.fn(), {
    cacheLabels: { 17: 'Queued · 1' },
    queuedCachePositions: { 17: 1 },
    onMoveFile: moveFile,
    pendingCacheRequests: new Set(['move:17']),
  })
  expect(layout(name).querySelector('[data-cache-move="up"]').disabled).toBe(true)
  expect(layout(name).querySelector('[data-cache-move="down"]').disabled).toBe(true)
})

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
