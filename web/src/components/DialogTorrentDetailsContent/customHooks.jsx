import { useCallback, useEffect, useRef, useState } from 'react'
import { cacheHost, settingsHost } from 'utils/Hosts'
import axios from 'axios'

export const useUpdateCache = hash => {
  const [cache, setCache] = useState({})
  const refresh = useRef(null)
  const refreshCache = useCallback(() => refresh.current?.(), [])

  useEffect(() => {
    if (!hash) return undefined

    let active = true
    let polling = false
    let issued = 0
    let displayed = 0
    const updateCache = async () => {
      const request = ++issued
      const response = await axios.post(cacheHost(), { action: 'get', hash }).catch(() => ({ data: {} }))
      if (active && request > displayed) {
        displayed = request
        setCache(response.data)
      }
    }

    refresh.current = updateCache
    const timerID = setInterval(async () => {
      if (polling) return
      polling = true
      await updateCache()
      polling = false
    }, 100)
    return () => {
      active = false
      refresh.current = null
      clearInterval(timerID)
    }
  }, [hash])

  return { cache, refreshCache }
}

export const useManualCacheRequests = (hash, refreshCache) => {
  const requests = useRef(new Set())
  const mounted = useRef(true)
  const [pending, setPending] = useState(() => new Set())
  const [feedback, setFeedback] = useState(null)

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const submit = useCallback(
    async ({ action, index = 0, direction }) => {
      const clear = action === 'clear'
      const key = clear ? 'clear' : action === 'move' ? `move:${index}` : index
      if (requests.current.has('clear') || requests.current.has(key) || (clear && requests.current.size)) return

      requests.current.add(key)
      setPending(new Set(requests.current))
      setFeedback(null)
      try {
        await axios.post(cacheHost(), {
          hash,
          action,
          ...(index > 0 && { index }),
          ...(direction && { direction }),
        })
        if (mounted.current) {
          setFeedback(current => (current?.error ? current : { action }))
          await refreshCache()
        }
      } catch (error) {
        if (mounted.current) setFeedback({ action, error })
      } finally {
        requests.current.delete(key)
        if (mounted.current) setPending(new Set(requests.current))
      }
    },
    [hash, refreshCache],
  )

  return { pending, feedback, submit }
}

export const useCreateCacheMap = cache => {
  const [cacheMap, setCacheMap] = useState([])

  useEffect(() => {
    const { PiecesCount, Pieces, Readers, ManualPieces } = cache

    const map = []

    for (let i = 0; i < PiecesCount; i++) {
      const { Size, Length, Priority } = Pieces?.[i] || {}

      const newPiece = { id: i, percentage: (Size / Length) * 100 || 0, priority: Priority || 0 }

      if (ManualPieces?.[i]) newPiece.isOnDisk = true
      Readers?.forEach(r => {
        if (i === r.Reader) newPiece.isReader = true
        if (i >= r.Start && i < r.End) newPiece.isReaderRange = true
      })

      map.push(newPiece)
    }
    setCacheMap(map)
  }, [cache])

  return cacheMap
}

export const useGetSettings = () => {
  const [settings, setSettings] = useState()
  useEffect(() => {
    axios.post(settingsHost(), { action: 'get' }).then(({ data }) => setSettings(data))
  }, [])

  return settings
}
