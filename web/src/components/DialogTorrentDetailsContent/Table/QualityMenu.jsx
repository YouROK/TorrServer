import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useQuery } from 'react-query'
import {
  Button,
  Dialog,
  Divider,
  DialogContent,
  List,
  ListItem,
  ListItemText,
  TextField,
  Typography,
} from '@material-ui/core'
import CopyToClipboard from 'react-copy-to-clipboard'
import FileCopyOutlined from '@material-ui/icons/FileCopyOutlined'
import Check from '@material-ui/icons/Check'
import { profilesURL, qualityURL } from 'utils/QualityProfiles'

import DialogHeader from '../DialogHeader'

const labels = {
  'hevc-5k30-v1': '5K',
  'hevc-4k30-v1': '4K',
  'avc-1440-v1': '1440p',
  'avc-1080-v1': '1080p',
  'avc-720-v1': '720p',
  'avc-480-v1': '480p',
}

async function getProfiles(url, signal) {
  const response = await fetch(url, { signal })
  if (!response.ok) throw new Error(String(response.status))
  const data = await response.json()
  if (!Array.isArray(data.profiles)) throw new Error('Invalid profile response')
  return data
}

function languageName(code, locale) {
  if (!code || code === 'und') return ''
  try {
    const name = new Intl.DisplayNames(locale, { type: 'language' }).of(code)
    return name.charAt(0).toUpperCase() + name.slice(1)
  } catch {
    // Some players lack DisplayNames, and media tags are not always language codes.
    return code
  }
}

function audioOptions(data, locale, fallback) {
  const indices = data?.audio || []
  const names = indices.map(index => {
    const track = data.audio_tracks?.find(item => item.index === index)
    const language = languageName(track?.language, locale)
    return [language, track?.title].filter(Boolean).join(' · ')
  })
  return indices.map((index, i) => {
    const name = names[i]
    const unique = names.indexOf(name) === names.lastIndexOf(name)
    const label = !name ? `${fallback} ${index + 1}` : unique ? name : `${name} (${index + 1})`
    return { index, label }
  })
}

export default function QualityMenu({ hash, fileID, mediaBase, original, onClose }) {
  const { t, i18n } = useTranslation()
  const locale = i18n?.resolvedLanguage || 'en'
  const [feedback, setFeedback] = useState(null)
  const [selected, setSelected] = useState(null)
  const url = profilesURL(hash, fileID)
  const { data, isLoading, isError, refetch } = useQuery(
    ['output-profiles', url],
    ({ signal }) => getProfiles(url, signal),
    {
      retry: false,
      cacheTime: 0,
      refetchOnWindowFocus: false,
    },
  )
  const tracks = audioOptions(data, locale, t('Quality.Track'))
  const audio = data?.audio?.includes(selected) ? selected : tracks[0]?.index ?? 0
  const copyItem = (key, link, primary, secondary) => {
    if (!link)
      return (
        <ListItem key={key} disabled>
          <ListItemText primary={primary} secondary={t('Quality.Https')} />
        </ListItem>
      )
    return (
      <CopyToClipboard key={key} text={link} onCopy={(value, ok) => setFeedback({ value, ok })}>
        <ListItem button component='button' type='button' style={{ padding: '4px 20px', minHeight: 60 }}>
          <ListItemText
            style={{ marginRight: 8 }}
            primaryTypographyProps={{ style: { fontWeight: 600 } }}
            primary={primary}
            secondary={secondary}
          />
          {feedback?.ok && feedback.value === link ? (
            <Check color='secondary' />
          ) : (
            <FileCopyOutlined fontSize='small' color='action' />
          )}
        </ListItem>
      </CopyToClipboard>
    )
  }
  return (
    <Dialog open fullWidth maxWidth='xs' onClose={onClose} aria-labelledby='quality-title'>
      <DialogHeader onClose={onClose} title={<span id='quality-title'>{t('Quality.Title')}</span>} />
      <DialogContent style={{ padding: 0 }}>
        <List disablePadding>
          {copyItem('source', String(original), t('Quality.Original'), t('Quality.OriginalHint'))}
        </List>
        <Divider />
        {data?.auth_required && <Typography style={{ padding: '8px 20px' }}>{t('Quality.Auth')}</Typography>}
        {tracks.length > 1 && data.profiles.length > 0 && (
          <div style={{ margin: '20px 20px 8px' }}>
            <TextField
              id='quality-audio-track'
              variant='outlined'
              size='small'
              select
              fullWidth
              label={t('Quality.Audio')}
              SelectProps={{ native: true }}
              value={audio}
              onChange={e => {
                setSelected(Number(e.target.value))
                setFeedback(null)
              }}
            >
              {tracks.map(({ index, label }) => (
                <option key={index} value={index}>
                  {label}
                </option>
              ))}
            </TextField>
          </div>
        )}
        <List disablePadding>
          {data?.profiles.map(q => {
            const [n, d] = q.fps.split('/').map(Number)
            const rate = Number((n / d).toFixed(3))
            const title = [labels[q.id] || q.id, q.codec === 'hevc' ? 'HEVC' : 'H.264'].join(' · ')
            return copyItem(
              q.id,
              qualityURL(hash, fileID, audio, q.id, mediaBase, data.auth_required),
              title,
              <>
                {q.width} × {q.height} · {rate.toLocaleString(locale)} FPS ·{' '}
                <span style={{ whiteSpace: 'nowrap' }}>
                  {(q.video_kbps / 1000).toLocaleString(locale)} {t('Quality.Mbps')}
                </span>
              </>,
            )
          })}
        </List>
        <div role='status' style={{ padding: '0 20px' }}>
          {isLoading && t('Quality.Loading')}
          {isError && (
            <>
              {t('Quality.Error')} <Button onClick={() => refetch()}>{t('Quality.Retry')}</Button>
            </>
          )}
          {data?.profiles.length === 0 && t('Quality.Empty')}
          {feedback?.ok && <Typography style={{ padding: '8px 0' }}>{t('Quality.Copied')}</Typography>}
          {feedback && !feedback.ok && (
            <TextField
              key={feedback.value}
              id='quality-manual-link'
              fullWidth
              label={t('Quality.Manual')}
              value={feedback.value}
              InputProps={{ readOnly: true }}
              inputRef={node => node?.select()}
            />
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}
