import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Button,
  CircularProgress,
  FormControl,
  FormControlLabel,
  FormGroup,
  FormHelperText,
  InputLabel,
  MenuItem,
  Select,
  Switch,
  TextField,
} from '@material-ui/core'
import { getRemoteClientStatus } from 'utils/RemoteClient'

import { SettingSectionLabel, SettingsStatusMessage } from './style'

const defaultPorts = { qbittorrent: 'http://192.168.1.10:8080', transmission: 'http://192.168.1.10:9091' }

export default function RemoteClientSettings({ settings, updateSettings }) {
  const { t } = useTranslation()
  const { RemoteClient } = settings || {}
  const {
    Enabled = false,
    Type = 'qbittorrent',
    URL = '',
    Username = '',
    Password = '',
    ApiKey = '',
    SavePath = '',
    Category = '',
    Paused = false,
  } = RemoteClient || {}
  const [checking, setChecking] = useState(false)
  const [versionResult, setVersionResult] = useState(null)

  const current = { Enabled, Type, URL, Username, Password, ApiKey, SavePath, Category, Paused }
  // The check uses the saved settings, so it is only offered while the form matches them.
  const [saved] = useState(() => JSON.stringify(current))
  const unsaved = JSON.stringify(current) !== saved
  const handleChange = (field, value) => {
    setVersionResult(null)
    updateSettings({ RemoteClient: { ...current, [field]: value } })
  }

  const handleCheckVersion = async () => {
    setChecking(true)
    setVersionResult(null)
    try {
      const { version, error } = await getRemoteClientStatus()
      setVersionResult(
        version
          ? { success: true, msg: `${t('RemoteClient.ConnectionSuccessful')}: ${version}` }
          : { success: false, msg: error || t('RemoteClient.SaveToCheck') },
      )
    } catch (e) {
      setVersionResult({ success: false, msg: e.message })
    }
    setChecking(false)
  }

  const fieldProps = { variant: 'outlined', size: 'small', fullWidth: true, style: { marginTop: 15 } }

  return (
    <>
      <SettingSectionLabel style={{ marginTop: '20px' }}>{t('RemoteClient.Settings')}</SettingSectionLabel>
      <FormGroup>
        <FormControlLabel
          control={
            <Switch checked={Enabled} onChange={e => handleChange('Enabled', e.target.checked)} color='secondary' />
          }
          label={t('RemoteClient.Enable')}
          labelPlacement='start'
        />
        <FormHelperText margin='none'>{t('RemoteClient.EnableHint')}</FormHelperText>
      </FormGroup>

      <div style={{ opacity: Enabled ? 1 : 0.5, pointerEvents: Enabled ? 'auto' : 'none' }}>
        <FormControl variant='outlined' size='small' fullWidth style={{ marginTop: 20 }}>
          <InputLabel id='remote-client-type-label'>{t('RemoteClient.Type')}</InputLabel>
          <Select
            labelId='remote-client-type-label'
            value={Type}
            onChange={e => handleChange('Type', e.target.value)}
            label={t('RemoteClient.Type')}
          >
            <MenuItem value='qbittorrent'>qBittorrent</MenuItem>
            <MenuItem value='transmission'>Transmission</MenuItem>
          </Select>
        </FormControl>

        <TextField
          {...fieldProps}
          label={t('RemoteClient.URL')}
          value={URL}
          onChange={e => handleChange('URL', e.target.value)}
          placeholder={defaultPorts[Type] || defaultPorts.qbittorrent}
        />
        <FormHelperText margin='none'>{t('RemoteClient.URLHint')}</FormHelperText>

        <TextField
          {...fieldProps}
          label={t('RemoteClient.Username')}
          value={Username}
          onChange={e => handleChange('Username', e.target.value)}
          autoComplete='off'
        />
        <TextField
          {...fieldProps}
          label={t('RemoteClient.Password')}
          type='password'
          value={Password}
          onChange={e => handleChange('Password', e.target.value)}
          autoComplete='new-password'
        />

        {Type === 'qbittorrent' && (
          <>
            <TextField
              {...fieldProps}
              label={t('RemoteClient.ApiKey')}
              type='password'
              value={ApiKey}
              onChange={e => handleChange('ApiKey', e.target.value)}
              autoComplete='new-password'
            />
            <FormHelperText margin='none'>{t('RemoteClient.ApiKeyHint')}</FormHelperText>
          </>
        )}

        <TextField
          {...fieldProps}
          label={t('RemoteClient.SavePath')}
          value={SavePath}
          onChange={e => handleChange('SavePath', e.target.value)}
        />
        <FormHelperText margin='none'>{t('RemoteClient.SavePathHint')}</FormHelperText>

        <TextField
          {...fieldProps}
          label={t('RemoteClient.Category')}
          value={Category}
          onChange={e => handleChange('Category', e.target.value)}
        />
        <FormHelperText margin='none'>{t('RemoteClient.CategoryHint')}</FormHelperText>

        <FormGroup style={{ marginTop: 10 }}>
          <FormControlLabel
            control={
              <Switch checked={Paused} onChange={e => handleChange('Paused', e.target.checked)} color='secondary' />
            }
            label={t('RemoteClient.Paused')}
            labelPlacement='start'
          />
        </FormGroup>

        <Button
          variant='outlined'
          color='secondary'
          onClick={handleCheckVersion}
          disabled={checking || !URL || unsaved}
          style={{ marginTop: 15 }}
          startIcon={checking ? <CircularProgress size={16} color='secondary' /> : null}
        >
          {t('RemoteClient.CheckConnection')}
        </Button>
        {unsaved && <FormHelperText margin='none'>{t('RemoteClient.SaveToCheck')}</FormHelperText>}
        {versionResult && (
          <SettingsStatusMessage severity={versionResult.success ? 'success' : 'error'}>
            {versionResult.msg}
          </SettingsStatusMessage>
        )}
      </div>
    </>
  )
}
