import { NoImageIcon } from 'icons'
import { humanizeSize, removeRedundantCharacters } from 'utils/Utils'
import { useEffect, useState } from 'react'
import { Button, ButtonGroup } from '@material-ui/core'
import ptt from 'parse-torrent-title'
import axios from 'axios'
import { viewedHost } from 'utils/Hosts'
import { GETTING_INFO, IN_DB } from 'torrentStates'
import CircularProgress from '@material-ui/core/CircularProgress'
import { useTranslation } from 'react-i18next'

import EpisodePicker from './EpisodePicker'
import { useOfflineFiles } from './OfflineFileButton'
import { useUpdateCache, useGetSettings } from './customHooks'
import DialogHeader from './DialogHeader'
import TorrentCache from './TorrentCache'
import Table from './Table'
import AllFiles from './AllFiles'
import DetailedView from './DetailedView'
import {
  DialogContentGrid,
  MainSection,
  Poster,
  SectionTitle,
  SectionSubName,
  WidgetWrapper,
  LoadingProgress,
  SectionHeader,
  CacheSection,
  TorrentFilesSection,
  Divider,
} from './style'
import { DownlodSpeedWidget, UploadSpeedWidget, PeersWidget, SizeWidget, StatusWidget, CategoryWidget } from './widgets'
import TorrentFunctions from './TorrentFunctions'
import { isFilePlayable } from './helpers'

const Loader = () => (
  <div style={{ minHeight: '80vh', display: 'grid', placeItems: 'center' }}>
    <CircularProgress color='secondary' />
  </div>
)

export default function DialogTorrentDetailsContent({ closeDialog, torrent }) {
  const { t } = useTranslation()
  const [isLoading, setIsLoading] = useState(true)
  const [isDetailedCacheView, setIsDetailedCacheView] = useState(false)
  const [viewedFileList, setViewedFileList] = useState()
  const [playableFileList, setPlayableFileList] = useState()
  const [seasonAmount, setSeasonAmount] = useState(null)
  const [selectedSeason, setSelectedSeason] = useState()
  const [filesView, setFilesView] = useState('playlist') // 'playlist' | 'all'
  const [isSnakeDebugMode] = useState(JSON.parse(localStorage.getItem('isSnakeDebugMode')) || false)

  const {
    poster,
    hash,
    title,
    category,
    name,
    stat,
    download_speed: downloadSpeed,
    upload_speed: uploadSpeed,
    torrent_size: torrentSize,
    loaded_size: loadedSize,
    offline_state: offlineState,
    offline_error: offlineError,
    active_peers: activePeers,
    bit_rate: bitRate,
    duration_seconds: durationSeconds,
    offline_pinned: offlinePinned,
    file_stats: torrentFileList,
  } = torrent
  const isOfflineTorrent = !!offlineState
  const offlineFiles = useOfflineFiles(hash, !!hash && !isOfflineTorrent)
  const hasFileDownload = Object.values(offlineFiles || {}).some(file => file.state === 'downloading')
  const measuredBitrate = Number(bitRate || (durationSeconds > 0 ? (8 * torrentSize) / durationSeconds : 0))
  let diagnostic = ''
  if (!offlineError && offlineState !== 'ready') {
    if (!torrentSize) {
      diagnostic = t('OfflineDiagMetadata', 'Waiting for torrent metadata')
    } else if (!activePeers && (offlineState === 'downloading' || hasFileDownload)) {
      diagnostic = t('OfflineDiagPeers', 'Waiting for peers that have the files')
    } else if (activePeers && !downloadSpeed) {
      diagnostic = t('OfflineDiagIdle', 'Peers are connected, but the server is receiving no data')
    } else if (downloadSpeed > 0 && measuredBitrate > downloadSpeed * 8) {
      diagnostic = t('OfflineDiagSlow', 'Download speed is below the video bitrate')
    }
  }
  const zeroSize = `0 ${t('B')}`
  const offlineProgressLabel = `${humanizeSize(loadedSize) || zeroSize} / ${humanizeSize(torrentSize) || zeroSize}`

  // An offline torrent has no stream cache: nothing to poll (the settings are fetched once for it)
  const cache = useUpdateCache(isOfflineTorrent ? undefined : hash)
  const settings = useGetSettings(isOfflineTorrent ? null : cache)

  const { Capacity, PiecesCount, PiecesLength, Filled } = cache

  useEffect(() => {
    if (playableFileList && seasonAmount === null) {
      const seasons = []
      playableFileList.forEach(({ path }) => {
        const currentSeason = ptt.parse(path).season
        if (currentSeason) {
          !seasons.includes(currentSeason) && seasons.push(currentSeason)
        }
      })
      seasons.length && setSelectedSeason(seasons[0])
      setSeasonAmount(seasons.sort((a, b) => a - b))
    }
  }, [playableFileList, seasonAmount])

  useEffect(() => {
    setPlayableFileList(torrentFileList?.filter(({ path }) => isFilePlayable(path)))
  }, [torrentFileList])

  // offline torrents have no stream cache and a ready one is never "working" (stat is IN_DB)
  const cacheLoaded = isOfflineTorrent || !!Object.entries(cache).length
  // A live offline torrent is shown as soon as its metadata (name and files) is known; a stored one
  // (paused / ready, stat IN_DB) right away.
  const torrentLoaded = isOfflineTorrent
    ? stat === IN_DB || !!(name && torrentFileList)
    : stat !== GETTING_INFO && stat !== IN_DB

  useEffect(() => {
    if (!cacheLoaded && !isLoading) setIsLoading(true)
    if (cacheLoaded && isLoading && torrentLoaded) setIsLoading(false)
  }, [cacheLoaded, torrentLoaded, isLoading])

  useEffect(() => {
    // getting viewed file list
    axios.post(viewedHost(), { action: 'list', hash }).then(({ data }) => {
      if (data) {
        const lst = data.map(itm => itm.file_index).sort((a, b) => a - b)
        setViewedFileList(lst)
      } else setViewedFileList()
    })
  }, [hash])

  const preloadPerc = settings?.PreloadCache
  const preloadSize = (Capacity / 100) * preloadPerc
  const bufferSize = preloadSize > 33554432 ? preloadSize : 33554432 // Not less than 32MB

  const getParsedTitle = () => {
    const newNameStringArr = []

    const torrentParsedName = name && ptt.parse(name)

    if (title !== name) {
      newNameStringArr.push(removeRedundantCharacters(title || name || ''))
    } else if (torrentParsedName?.title) newNameStringArr.push(removeRedundantCharacters(torrentParsedName?.title))

    // These 2 checks are needed to get year and resolution from torrent name if title does not have this info
    if (torrentParsedName?.year && !newNameStringArr[0]?.includes(torrentParsedName?.year))
      newNameStringArr.push(torrentParsedName?.year)
    if (torrentParsedName?.resolution && !newNameStringArr[0]?.includes(torrentParsedName?.resolution))
      newNameStringArr.push(torrentParsedName?.resolution)

    const newNameString = newNameStringArr.join('. ')

    // removeRedundantCharacters is returning ".." if it was "..."
    const lastDotShouldBeAdded =
      newNameString[newNameString.length - 1] === '.' && newNameString[newNameString.length - 2] === '.'

    return lastDotShouldBeAdded ? `${newNameString}.` : newNameString
  }

  return (
    <>
      <DialogHeader
        onClose={closeDialog}
        title={isDetailedCacheView ? t('DetailedCacheView.header') : t('TorrentDetails')}
        {...(isDetailedCacheView && { onBack: () => setIsDetailedCacheView(false) })}
      />

      <div
        style={{
          minHeight: '80vh',
          overflow: 'auto',
          ...(isDetailedCacheView && { display: 'flex', flexDirection: 'column' }),
        }}
      >
        {/* The loader is also shown while the torrent data is not complete yet, in the same render:
            the state above is updated by an effect, one render too late (e.g. right after an offline
            copy was removed the torrent is stored in the DB only and has no name). */}
        {isLoading || !cacheLoaded || !torrentLoaded ? (
          <div>
            <Loader />
            {diagnostic && <div role='status' style={{ padding: 12 }}>{diagnostic}</div>}
          </div>
        ) : isDetailedCacheView ? (
          <DetailedView
            downloadSpeed={downloadSpeed}
            uploadSpeed={uploadSpeed}
            torrent={torrent}
            torrentSize={torrentSize}
            PiecesCount={PiecesCount}
            PiecesLength={PiecesLength}
            stat={stat}
            cache={cache}
          />
        ) : (
          <DialogContentGrid>
            <MainSection>
              <Poster poster={poster}>
                {poster ? <img alt='poster' referrerPolicy='no-referrer' src={poster} /> : <NoImageIcon />}
              </Poster>

              <div>
                {title && name !== title ? (
                  getParsedTitle().length > 90 ? (
                    <>
                      <SectionTitle>{ptt.parse(name || '').title}</SectionTitle>
                      <SectionSubName mb={20}>{getParsedTitle()}</SectionSubName>
                    </>
                  ) : (
                    <>
                      <SectionTitle>{getParsedTitle()}</SectionTitle>
                      <SectionSubName mb={20}>{ptt.parse(name || '')?.title}</SectionSubName>
                    </>
                  )
                ) : (
                  <SectionTitle mb={20}>{getParsedTitle()}</SectionTitle>
                )}

                <WidgetWrapper>
                  <DownlodSpeedWidget data={downloadSpeed} />
                  <UploadSpeedWidget data={uploadSpeed} />
                  <PeersWidget data={torrent} />
                  <SizeWidget data={torrentSize} />
                  <StatusWidget stat={stat} />
                  <CategoryWidget data={category} />
                </WidgetWrapper>

                <Divider />

                <TorrentFunctions
                  hash={hash}
                  viewedFileList={viewedFileList}
                  playableFileList={playableFileList}
                  name={name}
                  title={title}
                  setViewedFileList={setViewedFileList}
                  offlineState={offlineState}
                  offlineError={offlineError}
                  offlinePinned={offlinePinned}
                  loadedSize={loadedSize}
                  torrentSize={torrentSize}
                />
              </div>
            </MainSection>

            <CacheSection>
              <SectionHeader>
                <SectionTitle mb={20}>
                  {isOfflineTorrent ? t('OfflineStorage', 'Offline storage') : t('Buffer')}
                </SectionTitle>
                {!isOfflineTorrent && bufferSize <= 33554432 && <SectionSubName>{t('BufferNote')}</SectionSubName>}
                {isOfflineTorrent ? (
                  <LoadingProgress
                    value={loadedSize || 0}
                    style={{ marginTop: '5px' }}
                    fullAmount={torrentSize || 0}
                    label={offlineProgressLabel}
                  />
                ) : (
                  <LoadingProgress
                    value={Filled}
                    style={{ marginTop: '5px' }}
                    fullAmount={bufferSize}
                    label={`${humanizeSize(bufferSize)} / ${humanizeSize(Filled) || `0 ${t('B')}`}`}
                  />
                )}
              </SectionHeader>

              {!isOfflineTorrent && (
                <>
                  <TorrentCache isMini cache={cache} isSnakeDebugMode={isSnakeDebugMode} />
                  <Button
                    style={{ marginTop: '30px' }}
                    variant='contained'
                    color='primary'
                    size='large'
                    onClick={() => setIsDetailedCacheView(true)}
                  >
                    {t('DetailedCacheView.button')}
                  </Button>
                </>
              )}
            </CacheSection>

            <TorrentFilesSection>
              <SectionTitle mb={20}>{t('TorrentContent')}</SectionTitle>
              {!isOfflineTorrent && playableFileList?.length > 1 && (
                <EpisodePicker hash={hash} files={playableFileList} season={selectedSeason} offlineFiles={offlineFiles} />
              )}
              {diagnostic && <div role='status' style={{ marginBottom: 12 }}>{diagnostic}</div>}

              <ButtonGroup style={{ marginBottom: '30px' }} color='secondary'>
                <Button
                  variant={filesView === 'playlist' ? 'contained' : 'outlined'}
                  onClick={() => setFilesView('playlist')}
                >
                  {t('Playlist')}
                </Button>
                <Button variant={filesView === 'all' ? 'contained' : 'outlined'} onClick={() => setFilesView('all')}>
                  {t('AllFiles')}
                </Button>
              </ButtonGroup>

              {filesView === 'all' ? (
                <AllFiles
                  files={torrentFileList}
                  hash={hash}
                  offlineFiles={offlineFiles}
                  allowOfflineFiles={!isOfflineTorrent}
                />
              ) : (
                <>
                  {seasonAmount?.length > 1 && (
                    <>
                      <SectionSubName mb={7}>{t('SelectSeason')}</SectionSubName>
                      <ButtonGroup style={{ marginBottom: '30px' }} color='secondary'>
                        {seasonAmount.map(season => (
                          <Button
                            key={season}
                            variant={selectedSeason === season ? 'contained' : 'outlined'}
                            onClick={() => setSelectedSeason(season)}
                          >
                            {season}
                          </Button>
                        ))}
                      </ButtonGroup>

                      <SectionTitle mb={20}>
                        {t('Season')} {selectedSeason}
                      </SectionTitle>
                    </>
                  )}

                  <Table
                    hash={hash}
                    playableFileList={playableFileList}
                    offlineFiles={offlineFiles}
                    allowOfflineFiles={!isOfflineTorrent}
                    viewedFileList={viewedFileList}
                    selectedSeason={selectedSeason}
                    seasonAmount={seasonAmount}
                  />
                </>
              )}
            </TorrentFilesSection>
          </DialogContentGrid>
        )}
      </div>
    </>
  )
}
