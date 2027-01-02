import ReactDOM from 'react-dom'
import { act, Simulate } from 'react-dom/test-utils'
import axios from 'axios'
import i18n from 'i18n'

import SearchDialog from './SearchDialog'

jest.mock('axios')
jest.mock('components/Add/helpers', () => ({}))
jest.mock('style/CustomMaterialUiStyles', () => {
  const React = jest.requireActual('react')
  return {
    StyledDialog: React.forwardRef(({ children }, ref) => <div ref={ref}>{children}</div>),
    StyledHeader: ({ children }) => <header>{children}</header>,
  }
})
jest.mock('./style', () => ({ Content: ({ children }) => <div>{children}</div> }))

const result = { Title: 'Example release', Magnet: 'magnet:?xt=urn:btih:example' }
const failed = indexes => ({ 'x-torznab-failed-indexes': indexes })

let container
const mountDialog = async () => {
  // eslint-disable-next-line testing-library/no-unnecessary-act -- ReactDOM.render needs act to flush effects.
  await act(async () => {
    ReactDOM.render(<SearchDialog handleClose={jest.fn()} />, container)
  })
}
const search = async () => {
  await act(async () => {
    const input = container.querySelector('input[type="text"]')
    Simulate.change(input, { target: { value: 'Example' } })
  })
  await act(async () => {
    Simulate.keyDown(container.querySelector('input[type="text"]'), { key: 'Enter' })
  })
}
const alert = () => container.querySelector('[role="alert"]')?.textContent

beforeEach(async () => {
  await i18n.changeLanguage('en')
  container = document.createElement('div')
  document.body.appendChild(container)
  axios.get.mockReset()
  axios.post.mockReset()
  axios.post.mockResolvedValue({
    data: {
      EnableRutorSearch: true,
      TorznabUrls: [
        { Name: 'Archive', Host: 'https://indexer-a.example/rest', Key: 'example-key-a' },
        { Name: '', Host: 'https://indexer-b.example/rest', Key: 'example-key-b' },
      ],
    },
  })
})
afterEach(() => {
  act(() => {
    ReactDOM.unmountComponentAtNode(container)
  })
  container.remove()
  jest.restoreAllMocks()
})

test('shows failed tracker names alongside results and clears the warning on a successful empty search', async () => {
  axios.get.mockResolvedValueOnce({ data: [result], headers: failed('0,1') }).mockResolvedValueOnce({ data: [] })
  await mountDialog()
  await search()
  expect(container.textContent).toContain(result.Title)
  expect(alert()).toBe('Torznab search failed on Archive, indexer #2.')
  expect(container.textContent).not.toContain('No results')

  await search()
  expect(alert()).toBeUndefined()
  expect(container.textContent).toContain('No results')
})

test('uses English fallback and an index number when settings cannot be loaded', async () => {
  await i18n.changeLanguage('fr')
  axios.post.mockRejectedValue(new Error('settings unavailable'))
  axios.get.mockResolvedValue({ data: [], headers: failed('2') })
  await mountDialog()
  await search()
  expect(alert()).toBe('Torznab search failed on indexer #3.')
  expect(container.textContent).not.toContain(i18n.t('Torznab.NoResultsFound'))
})

test('shows the Russian warning when all configured sources fail', async () => {
  await i18n.changeLanguage('ru')
  axios.get.mockResolvedValue({ data: [], headers: failed('0,1') })
  await mountDialog()
  await search()
  expect(alert()).toBe('Не удалось выполнить поиск через Archive, источник №2.')
  expect(container.textContent).not.toContain(i18n.t('Torznab.NoResultsFound'))
})

test('shows a search request failure instead of an empty result', async () => {
  axios.get.mockRejectedValue(new Error('request failed'))
  await mountDialog()
  await search()
  expect(alert()).toBe('Search failed')
  expect(container.textContent).not.toContain('No results')
})

test('Rutor still uses its own endpoint with no Torznab warning', async () => {
  axios.get.mockResolvedValue({ data: [result], headers: failed('0') })
  jest.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    top: 0,
    left: 0,
    bottom: 20,
    right: 100,
    width: 100,
    height: 20,
  })
  await mountDialog()
  act(() => {
    Simulate.mouseDown(container.querySelector('[aria-haspopup="listbox"]'), { button: 0 })
  })
  act(() => {
    Simulate.click(document.querySelector('[role="option"][data-value="rutor"]'))
  })
  await search()
  expect(axios.get).toHaveBeenCalledWith(expect.stringMatching(/\/search$/), { params: { query: 'Example' } })
  expect(axios.get.mock.calls[0][0]).not.toContain('/torznab')
  expect(alert()).toBeUndefined()
  expect(container.textContent).toContain(result.Title)
})
