import { qualityURL } from 'utils/QualityProfiles'

jest.mock('utils/Hosts', () => ({ getTorrServerHost: () => 'https://example.org/ts' }))

test('a copied profile preserves the external media base, audio and reverse proxy prefix', () => {
  expect(qualityURL('abc', 3, 1, 'hevc-5k30-v1', 'https://media.example.org:444')).toBe(
    'https://media.example.org:444/ts/gst/abc/master.m3u8?index=3&audio=1&profile=hevc-5k30-v1',
  )
})
test('a protected link cannot fall back to cleartext or carry credentials', () => {
  const link = qualityURL('abc', 9, 0, 'avc-720-v1', 'http://media.example.org', true)
  expect(link).toMatch(/^https:/)
  expect(link).not.toContain('@')
})
