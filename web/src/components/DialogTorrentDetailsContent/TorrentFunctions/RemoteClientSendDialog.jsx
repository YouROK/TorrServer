import axios from 'axios'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Button,
  Checkbox,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControlLabel,
  List,
  ListItem,
  ListItemIcon,
  ListItemText,
} from '@material-ui/core'
import { torrentsHost } from 'utils/Hosts'
import { humanizeSize } from 'utils/Utils'
import { sendToRemoteClient } from 'utils/RemoteClient'

// RemoteClientSendDialog lets the user pick which files of a TorrServer torrent
// the remote client should download, then sends it. onDone receives a status message.
export default function RemoteClientSendDialog({ hash, title, clientName, onClose, onDone }) {
  const { t } = useTranslation()
  const [files, setFiles] = useState(null) // null while loading
  const [selected, setSelected] = useState(new Set())
  const [sending, setSending] = useState(false)

  useEffect(() => {
    let active = true
    axios
      .post(torrentsHost(), { action: 'get', hash })
      .then(({ data }) => data?.file_stats || [])
      .catch(() => [])
      .then(list => {
        if (!active) return
        setFiles(list)
        setSelected(new Set(list.map(({ id }) => id)))
      })
    return () => {
      active = false
    }
  }, [hash])

  const allSelected = !!files && selected.size === files.length
  const toggle = id => {
    const next = new Set(selected)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    setSelected(next)
  }
  const toggleAll = () => setSelected(allSelected ? new Set() : new Set(files.map(({ id }) => id)))

  const send = async () => {
    setSending(true)
    try {
      // Everything selected (or no file list known): let the client download it all.
      const ids = allSelected ? [] : [...selected]
      const { duplicate } = await sendToRemoteClient({ hash, title, files: ids })
      onDone(t(duplicate ? 'RemoteClient.AlreadyAdded' : 'RemoteClient.Sent', { client: clientName }))
    } catch (e) {
      onDone(`${t('RemoteClient.SendFailed', { client: clientName })}: ${e.message}`)
    }
  }

  const showList = files && files.length > 1

  return (
    <Dialog open onClose={sending ? undefined : onClose} fullWidth maxWidth='sm'>
      <DialogTitle>{t('RemoteClient.SendTo', { client: clientName })}</DialogTitle>
      <DialogContent dividers>
        {!files && <CircularProgress color='secondary' />}
        {files && !showList && <div>{title}</div>}
        {showList && (
          <>
            <FormControlLabel
              control={
                <Checkbox
                  checked={allSelected}
                  indeterminate={selected.size > 0 && !allSelected}
                  onChange={toggleAll}
                  color='secondary'
                />
              }
              label={`${t('RemoteClient.SelectAll')} (${selected.size}/${files.length})`}
            />
            <List dense>
              {files.map(({ id, path, length }) => (
                <ListItem key={id} button onClick={() => toggle(id)} style={{ paddingLeft: 0 }}>
                  <ListItemIcon style={{ minWidth: 42 }}>
                    <Checkbox edge='start' checked={selected.has(id)} tabIndex={-1} disableRipple color='secondary' />
                  </ListItemIcon>
                  <ListItemText
                    primary={path}
                    secondary={humanizeSize(length)}
                    primaryTypographyProps={{ style: { wordBreak: 'break-all' } }}
                  />
                </ListItem>
              ))}
            </List>
          </>
        )}
      </DialogContent>
      <DialogActions>
        {showList && selected.size === 0 && (
          <span style={{ marginRight: 'auto', paddingLeft: 8 }}>{t('RemoteClient.NoFiles')}</span>
        )}
        <Button onClick={onClose} color='secondary' variant='outlined' disabled={sending}>
          {t('Cancel')}
        </Button>
        <Button
          onClick={send}
          color='secondary'
          variant='contained'
          disabled={!files || sending || (showList && selected.size === 0)}
          startIcon={sending ? <CircularProgress size={16} color='secondary' /> : null}
        >
          {t('RemoteClient.Send')}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
