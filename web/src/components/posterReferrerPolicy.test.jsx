import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import { QueryClient, QueryClientProvider } from 'react-query'
import { ThemeProvider } from 'styled-components'
import axios from 'axios'
import getStyledComponentsTheme from 'style/getStyledComponentsTheme'

import MultiAddDialog from './Add/MultiAddDialog'
import RightSideComponent from './Add/RightSideComponent'
import DialogTorrentDetailsContent from './DialogTorrentDetailsContent'
import TorrentCard from './TorrentCard'

jest.mock('axios')
jest.mock('i18n', () => ({ t: key => key }))
jest.mock('react-i18next', () => ({
  useTranslation: () => ({ t: key => key, i18n: { language: 'en' } }),
}))
jest.mock('parse-torrent', () => ({ remote: () => {} }))
jest.mock('components/App', () => {
  const React = jest.requireActual('react')
  return { DarkModeContext: React.createContext({ isDarkMode: false }) }
})
jest.mock('components/VideoPlayer', () => () => null)
jest.mock('components/DialogTorrentDetailsContent/customHooks', () => ({
  useUpdateCache: () => ({ Capacity: 1, PiecesCount: 0 }),
  useGetSettings: () => ({}),
}))
jest.mock('components/DialogTorrentDetailsContent/TorrentCache', () => () => null)
jest.mock('components/DialogTorrentDetailsContent/TorrentFunctions', () => () => null)

const poster = 'https://images.example/poster.jpg'
const suggestion = 'https://images.example/suggestion.jpg'
const torrent = { hash: 'sample-hash', title: 'Sample', name: 'Sample', poster, stat: 3, file_stats: [] }

let container
const mount = element =>
  // eslint-disable-next-line testing-library/no-unnecessary-act -- this is ReactDOM.render, not Testing Library
  act(async () => {
    ReactDOM.render(
      <QueryClientProvider client={new QueryClient()}>
        <ThemeProvider theme={getStyledComponentsTheme('light')}>{element}</ThemeProvider>
      </QueryClientProvider>,
      container,
    )
  })

// The multi-file dialog is rendered in a portal, so look in the whole document
const posters = () => Array.from(document.querySelectorAll('img[alt="poster"]'), img => img.outerHTML)

// React sets the attributes in the order of the JSX props, so the policy has to come before src: WebKit sends the
// request as soon as src is set, and Chromium and Firefox can do so for an image that they have shown before.
const withoutReferrer = src => expect.stringContaining(`referrerpolicy="no-referrer" src="${src}"`)

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  axios.get.mockResolvedValue({ data: {} })
  axios.post.mockResolvedValue({ data: [] })
  global.fetch = jest.fn(() => Promise.resolve({ ok: true, json: () => Promise.resolve([]) }))
})

afterEach(() => {
  act(() => {
    ReactDOM.unmountComponentAtNode(container)
  })
  container.remove()
  delete global.fetch
})

test('torrent card requests the poster without a referrer', async () => {
  await mount(<TorrentCard torrent={torrent} />)
  expect(posters()).toEqual([withoutReferrer(poster)])
})

test('torrent details request the poster without a referrer', async () => {
  await mount(<DialogTorrentDetailsContent torrent={torrent} closeDialog={() => {}} />)
  expect(posters()).toEqual([withoutReferrer(poster)])
})

test('add dialog requests the poster and the suggestions without a referrer', async () => {
  await mount(
    <RightSideComponent
      isTorrentSourceCorrect
      isPosterUrlCorrect
      title=''
      category=''
      currentLang='en'
      posterUrl={poster}
      posterList={[poster, suggestion]}
    />,
  )
  expect(posters()).toEqual([withoutReferrer(poster), withoutReferrer(suggestion)])
})

test('multi-file add dialog requests the poster without a referrer', async () => {
  await mount(<MultiAddDialog files={[new File([], 'Sample.torrent')]} handleClose={() => {}} />)
  await act(async () => {
    Simulate.change(document.querySelector('input[type="url"]'), { target: { value: poster } })
  })
  expect(posters()).toEqual([withoutReferrer(poster)])
})
