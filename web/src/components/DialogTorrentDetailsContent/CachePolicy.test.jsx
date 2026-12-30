/* eslint-disable testing-library/no-unnecessary-act -- These tests use ReactDOM, not Testing Library. */
import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import axios from 'axios'

import CachePolicy from './CachePolicy'

const translate = key => key
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: translate }) }))
jest.mock('axios')
jest.mock('utils/Hosts', () => ({ cacheHost: () => '/cache' }))
jest.mock('utils/Utils', () => ({ humanizeSize: value => String(value) }))

let container
let status
const button = text => Array.from(container.querySelectorAll('button')).find(el => el.textContent === text)
const mountPolicy = async () => {
  await act(async () => {
    ReactDOM.render(<CachePolicy hash='movie' onPolicy={() => {}} />, container)
  })
}

beforeEach(() => {
  jest.useFakeTimers()
  container = document.createElement('div')
  document.body.appendChild(container)
  status = {
    policy: { cache_size: 0, preload: null, read_ahead: null, keep: false },
    state: 'idle',
    total: 500,
    completed: 0,
  }
  axios.post.mockImplementation(() => Promise.resolve({ data: status }))
})
afterEach(() => {
  act(() => {
    ReactDOM.unmountComponentAtNode(container)
  })
  container.remove()
  jest.clearAllMocks()
  jest.useRealTimers()
})

test('individual settings preserve zero preload and do not submit protection fields', async () => {
  await mountPolicy()
  const inputs = container.querySelectorAll('input')
  act(() => {
    Simulate.change(inputs[0], { target: { value: '2048' } })
    Simulate.change(inputs[1], { target: { value: '0' } })
  })
  await act(async () => Simulate.click(button('TorrentCache.SaveSettings')))
  expect(axios.post).toHaveBeenLastCalledWith('/cache', {
    action: 'set_policy',
    hash: 'movie',
    policy: { cache_size: 2147483648, preload: 0, read_ahead: null },
  })
})

test('download and pause are distinct operations and pause keeps protection', async () => {
  await mountPolicy()
  status = { ...status, policy: { ...status.policy, keep: true }, state: 'downloading' }
  await act(async () => Simulate.click(button('TorrentCache.Download')))
  expect(axios.post).toHaveBeenLastCalledWith('/cache', { action: 'download', hash: 'movie' })
  expect(button('TorrentCache.Download').disabled).toBe(true)
  expect(container.textContent).toContain('TorrentCache.Protected')
  await act(async () => Simulate.click(button('TorrentCache.Pause')))
  expect(axios.post).toHaveBeenLastCalledWith('/cache', { action: 'pause', hash: 'movie' })
})

test('clearing all overrides allows saving inherited settings during a protected download', async () => {
  status = {
    ...status,
    policy: { cache_size: 70000 * 1024 * 1024, preload: 20, read_ahead: 95, keep: true, download: true },
    state: 'downloading',
  }
  await mountPolicy()
  const inputs = container.querySelectorAll('input')
  act(() => {
    Array.from(inputs).forEach(input => Simulate.change(input, { target: { value: '' } }))
  })
  expect(button('TorrentCache.SaveSettings').disabled).toBe(false)
  await act(async () => Simulate.click(button('TorrentCache.SaveSettings')))
  expect(axios.post).toHaveBeenLastCalledWith('/cache', {
    action: 'set_policy',
    hash: 'movie',
    policy: { cache_size: 0, preload: null, read_ahead: null },
  })
})

test('use global settings saves immediately and clears fields only after server acknowledgement', async () => {
  status = {
    ...status,
    policy: { cache_size: 70000 * 1024 * 1024, preload: 20, read_ahead: 95, keep: true, download: true },
    state: 'downloading',
  }
  await mountPolicy()
  // The reset remains available even if a field contains an invalid draft.
  act(() => Simulate.change(container.querySelector('input'), { target: { value: '0' } }))
  expect(button('TorrentCache.SaveSettings').disabled).toBe(true)
  expect(button('TorrentCache.UseGlobal').disabled).toBe(false)
  status = { ...status, policy: { ...status.policy, cache_size: 0, preload: null, read_ahead: null } }
  await act(async () => Simulate.click(button('TorrentCache.UseGlobal')))
  expect(axios.post).toHaveBeenLastCalledWith('/cache', {
    action: 'set_policy',
    hash: 'movie',
    policy: { cache_size: 0, preload: null, read_ahead: null },
  })
  expect(Array.from(container.querySelectorAll('input')).map(input => input.value)).toEqual(['', '', ''])
  expect(container.textContent).toContain('TorrentCache.Saved')
  expect(container.textContent).toContain('TorrentCache.Protected')
  expect(button('TorrentCache.Pause')).toBeDefined()
})
