import { getTorrServerHost } from './Hosts'
import { externalLink } from './MediaBase'

export const profilesURL = (hash, index) =>
  `${getTorrServerHost()}/gst/${encodeURIComponent(hash)}/profiles?index=${encodeURIComponent(index)}`

export const qualityURL = (hash, index, audio, profileID, mediaBase, protectedLink = false) => {
  const path = `${getTorrServerHost()}/gst/${encodeURIComponent(hash)}/master.m3u8`
  let url = new URL(externalLink(path, mediaBase), window.location.href)
  if (protectedLink && url.protocol !== 'https:') {
    url = new URL(path, window.location.href)
    if (url.protocol !== 'https:') return null
  }
  url.username = ''
  url.password = ''
  url.search = new URLSearchParams({ index, audio, profile: profileID }).toString()
  return url.href
}
