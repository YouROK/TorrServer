import axios from 'axios'
import { useEffect, useState } from 'react'

import { remoteClientHost } from './Hosts'

const clientNames = { qbittorrent: 'qBittorrent', transmission: 'Transmission' }

export const remoteClientName = type => clientNames[type] || type || ''

// useRemoteClient reports whether a remote torrent client is configured.
export const useRemoteClient = () => {
  const [status, setStatus] = useState({ enabled: false, type: '' })

  useEffect(() => {
    let active = true
    axios
      .get(remoteClientHost())
      .then(({ data }) => active && setStatus({ enabled: !!data?.enabled, type: data?.type || '' }))
      .catch(() => {})
    return () => {
      active = false
    }
  }, [])

  return { ...status, name: remoteClientName(status.type) }
}

const serverError = e => new Error(e.response?.data?.error || e.message)

// sendToRemoteClient sends a torrent (by TorrServer hash or by link) to the remote client.
// files: TorrServer file ids to download; empty or omitted downloads everything.
// Resolves to { duplicate } or rejects with an Error carrying the server message.
export const sendToRemoteClient = async ({ hash, link, title, files }) => {
  try {
    const { data } = await axios.post(remoteClientHost(), { hash, link, title, files })
    return { duplicate: !!data?.duplicate }
  } catch (e) {
    throw serverError(e)
  }
}

// getRemoteClientStatus resolves to { enabled, type, version, error } for the saved
// settings; when enabled the server connects to the client to read its version.
export const getRemoteClientStatus = async () => {
  try {
    const { data } = await axios.get(remoteClientHost())
    return data || {}
  } catch (e) {
    throw serverError(e)
  }
}
