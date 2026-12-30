import { useEffect, useRef, useState } from 'react'
import { Button, TextField } from '@material-ui/core'
import axios from 'axios'
import { useTranslation } from 'react-i18next'
import { cacheHost } from 'utils/Hosts'
import { humanizeSize } from 'utils/Utils'

const inheritedPolicy = { cache_size: 0, preload: null, read_ahead: null }
const policyFields = policy => ({
  cache: policy.cache_size ? policy.cache_size / (1024 * 1024) : '',
  preload: policy.preload ?? '',
  ahead: policy.read_ahead ?? '',
})

export default function CachePolicy({ hash, onPolicy }) {
  const { t } = useTranslation()
  const [status, setStatus] = useState()
  const [fields, setFields] = useState({ cache: '', preload: '', ahead: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const initialized = useRef(false)

  useEffect(() => {
    let active = true
    initialized.current = false
    setStatus(undefined)
    setSaved(false)
    const update = async () => {
      try {
        const { data } = await axios.post(cacheHost(), {
          action: 'policy',
          hash,
        })
        if (!active) return
        setStatus(data)
        onPolicy(data.policy)
        if (!initialized.current) {
          setFields(policyFields(data.policy))
          initialized.current = true
        }
      } catch (err) {
        if (active) setError(err.response?.data?.error || t('TorrentCache.RequestFailed'))
      }
    }
    update()
    const timer = setInterval(update, 2000)
    return () => {
      active = false
      clearInterval(timer)
    }
  }, [hash, onPolicy, t])

  const action = async (name, policy) => {
    setBusy(true)
    setError('')
    try {
      const { data } = await axios.post(cacheHost(), {
        action: name,
        hash,
        ...(policy && { policy }),
      })
      setStatus(data)
      onPolicy(data.policy)
      if (name === 'set_policy') {
        setFields(policyFields(data.policy))
        setSaved(true)
      }
    } catch (err) {
      setError(err.response?.data?.error || t('TorrentCache.RequestFailed'))
    } finally {
      setBusy(false)
    }
  }
  const valid =
    (fields.cache === '' || (Number.isInteger(Number(fields.cache)) && Number(fields.cache) >= 1)) &&
    (fields.preload === '' ||
      (Number.isInteger(Number(fields.preload)) && Number(fields.preload) >= 0 && Number(fields.preload) <= 100)) &&
    (fields.ahead === '' ||
      (Number.isInteger(Number(fields.ahead)) && Number(fields.ahead) >= 5 && Number(fields.ahead) <= 100))

  return (
    <section style={{ marginTop: 24 }} aria-label={t('TorrentCache.Title')}>
      <h3>{t('TorrentCache.Title')}</h3>
      <p>{t('TorrentCache.Inherit')}</p>
      <p>{t('TorrentCache.SaveHint')}</p>
      {[
        ['cache', 'CacheMB', 1, undefined],
        ['preload', 'Preload', 0, 100],
        ['ahead', 'ReadAhead', 5, 100],
      ].map(([key, label, min, max]) => (
        <TextField
          key={key}
          type='number'
          label={t(`TorrentCache.${label}`)}
          value={fields[key]}
          disabled={busy || !status}
          fullWidth
          margin='normal'
          variant='outlined'
          inputProps={{ min, max, step: 1 }}
          onChange={event => {
            const { value } = event.target
            setSaved(false)
            setFields(current => ({ ...current, [key]: value }))
          }}
        />
      ))}
      <Button
        disabled={busy || !status || !valid}
        variant='contained'
        color='secondary'
        onClick={() =>
          action('set_policy', {
            cache_size: fields.cache === '' ? 0 : Number(fields.cache) * 1024 * 1024,
            preload: fields.preload === '' ? null : Number(fields.preload),
            read_ahead: fields.ahead === '' ? null : Number(fields.ahead),
          })
        }
      >
        {t('TorrentCache.SaveSettings')}
      </Button>
      <Button
        disabled={busy || !status}
        variant='outlined'
        color='secondary'
        onClick={() => action('set_policy', inheritedPolicy)}
      >
        {t('TorrentCache.UseGlobal')}
      </Button>
      {saved && <p role='status'>{t('TorrentCache.Saved')}</p>}
      <p>{t('TorrentCache.FullHint')}</p>
      <Button
        disabled={busy || !status || status.state === 'downloading'}
        variant='contained'
        color='primary'
        onClick={() => action('download')}
      >
        {t('TorrentCache.Download')}
      </Button>
      {status?.state === 'downloading' && (
        <Button disabled={busy} onClick={() => action('pause')}>
          {t('TorrentCache.Pause')}
        </Button>
      )}
      {status?.policy.keep && (
        <>
          <p>{t('TorrentCache.Protected')}</p>
          <Button
            disabled={busy}
            onClick={() => {
              // This explicitly removes protection; future cache eviction can delete data.
              // eslint-disable-next-line no-alert -- releasing protection permits data eviction
              if (window.confirm(t('TorrentCache.ReleaseConfirm'))) action('release')
            }}
          >
            {t('TorrentCache.Release')}
          </Button>
        </>
      )}
      {status && (
        <p role='status'>
          {t(`TorrentCache.State.${status.state}`)}
          {status.total > 0 && ` · ${humanizeSize(status.completed)} / ${humanizeSize(status.total)}`}
        </p>
      )}
      {(error || status?.error) && <p role='alert'>{error || status.error}</p>}
    </section>
  )
}
