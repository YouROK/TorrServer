import { NoImageIcon } from 'icons'
import { humanizeSize, removeRedundantCharacters } from 'utils/Utils'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, ButtonGroup, Dialog, DialogActions, DialogTitle, LinearProgress, Typography } from '@material-ui/core'
import ptt from 'parse-torrent-title'
import axios from 'axios'
import { viewedHost } from 'utils/Hosts'
import { GETTING_INFO, IN_DB } from 'torrentStates'
import CircularProgress from '@material-ui/core/CircularProgress'
import { useTranslation } from 'react-i18next'

import { useUpdateCache, useGetSettings, useManualCacheRequests } from './customHooks'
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
  ManualCacheSection,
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
  const [isClearCacheOpen, setIsClearCacheOpen] = useState(false)
  const [requestedCacheBytes, setRequestedCacheBytes] = useState(0)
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
    file_stats: torrentFileList,
  } = torrent

  const { cache, refreshCache } = useUpdateCache(hash)
  const settings = useGetSettings()
  const {
    pending: pendingCacheRequests,
    feedback: cacheFeedback,
    submit: requestManualCache,
  } = useManualCacheRequests(hash, refreshCache)
  const cacheFile = useCallback(
    index => {
      setRequestedCacheBytes(index === 0 ? torrentSize : torrentFileList?.find(file => file.id === index)?.length || 0)
      return requestManualCache({ action: 'preload', index })
    },
    [requestManualCache, torrentFileList, torrentSize],
  )
  const moveCacheFile = useCallback(
    (index, direction) => requestManualCache({ action: 'move', index, direction }),
    [requestManualCache],
  )
  const closeClearCache = () => setIsClearCacheOpen(false)
  const isClearRequest = cacheFeedback?.action === 'clear'
  const cacheRequestError = cacheFeedback?.error
  const cacheRequestSucceeded = cacheFeedback && !cacheRequestError

  const { Capacity, PiecesCount, PiecesLength, Filled, ManualCache, ManualFileBytes } = cache
  const {
    Running: cacheRunning,
    RunningIndex: runningCacheIndex,
    Queued: queuedCachePositions,
    Target: cacheTarget = 0,
    Loaded: cacheLoaded = 0,
    Cached: cachedBytes = 0,
    Capacity: manualCacheCapacity,
    Used: manualCacheUsed = 0,
    Evicted: evictedCacheBytes = 0,
    Error: diskCacheError,
  } = ManualCache || {}
  const cacheLabels = useMemo(() => {
    const labels = {}
    pendingCacheRequests.forEach(index => {
      if (typeof index === 'number') labels[index] = t('CacheTorrent.submitting')
    })
    Object.entries(queuedCachePositions || {}).forEach(([index, position]) => {
      labels[index] = t('CacheTorrent.queued', { position })
    })
    if (cacheRunning && Number.isInteger(runningCacheIndex)) labels[runningCacheIndex] = t('CacheTorrent.running')
    return labels
  }, [cacheRunning, runningCacheIndex, queuedCachePositions, pendingCacheRequests, t])
  const formatCacheSize = size => humanizeSize(size) || `0 ${t('B')}`
  const clearingCache = pendingCacheRequests.has('clear')
  const cacheAction = t('CacheTorrent.button')
  const cacheProgressLabel = `${formatCacheSize(cacheLoaded)} / ${formatCacheSize(cacheTarget)}`
  const diskCapacity = manualCacheCapacity || settings?.ManualCacheSize || 1024 * 1024 * 1024
  const queuePositions = Object.values(queuedCachePositions || {})
  const wholeCacheStatus = pendingCacheRequests.has(0)
    ? t('CacheTorrent.submitting')
    : cacheRunning
    ? t('CacheTorrent.running')
    : queuePositions.length
    ? t('CacheTorrent.queued', { position: Math.min(...queuePositions) })
    : cacheLabels[0]
  const allFilesScheduled =
    torrentFileList?.length > 0 &&
    torrentFileList.every(({ id, length }) => cacheLabels[id] || (length > 0 && ManualFileBytes?.[id] >= length))
  const selectionTooLarge = requestedCacheBytes > diskCapacity
  const torrentTooLarge = torrentSize > diskCapacity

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

  useEffect(() => {
    const cacheLoaded = !!Object.entries(cache).length
    const torrentLoaded = stat !== GETTING_INFO && stat !== IN_DB

    if (!cacheLoaded && !isLoading) setIsLoading(true)
    if (cacheLoaded && isLoading && torrentLoaded) setIsLoading(false)
  }, [stat, cache, isLoading])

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
      newNameStringArr.push(removeRedundantCharacters(title))
    } else if (torrentParsedName?.title) newNameStringArr.push(removeRedundantCharacters(torrentParsedName?.title))

    // These 2 checks are needed to get year and resolution from torrent name if title does not have this info
    if (torrentParsedName?.year && !newNameStringArr[0].includes(torrentParsedName?.year))
      newNameStringArr.push(torrentParsedName?.year)
    if (torrentParsedName?.resolution && !newNameStringArr[0].includes(torrentParsedName?.resolution))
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
        {...(isDetailedCacheView && {
          onBack: () => setIsDetailedCacheView(false),
        })}
      />

      <div
        style={{
          minHeight: '80vh',
          overflow: 'auto',
          ...(isDetailedCacheView && {
            display: 'flex',
            flexDirection: 'column',
          }),
        }}
      >
        {isLoading ? (
          <Loader />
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
              <Poster poster={poster}>{poster ? <img alt='poster' src={poster} /> : <NoImageIcon />}</Poster>

              <div>
                {title && name !== title ? (
                  getParsedTitle().length > 90 ? (
                    <>
                      <SectionTitle>{ptt.parse(name).title}</SectionTitle>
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
                />
              </div>
            </MainSection>

            <CacheSection>
              <SectionHeader>
                <SectionTitle mb={20}>{t('Buffer')}</SectionTitle>
                {bufferSize <= 33554432 && <SectionSubName>{t('BufferNote')}</SectionSubName>}
                <LoadingProgress
                  value={Filled}
                  style={{ marginTop: '5px' }}
                  fullAmount={bufferSize}
                  label={`${humanizeSize(bufferSize)} / ${humanizeSize(Filled) || `0 ${t('B')}`}`}
                />
              </SectionHeader>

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

              <ManualCacheSection>
                <div className='manual-cache-actions'>
                  <Button
                    variant='contained'
                    color='primary'
                    size='large'
                    aria-label={[cacheAction, wholeCacheStatus].filter(Boolean).join(' · ')}
                    data-cache-index={0}
                    disabled={
                      clearingCache || pendingCacheRequests.has(0) || Boolean(cacheLabels[0]) || allFilesScheduled
                    }
                    onClick={() => cacheFile(0)}
                  >
                    {wholeCacheStatus || cacheAction}
                  </Button>
                  <Button
                    variant='outlined'
                    color='secondary'
                    size='large'
                    disabled={pendingCacheRequests.size > 0}
                    onClick={() => setIsClearCacheOpen(true)}
                  >
                    {t('CacheTorrent.clear')}
                  </Button>
                </div>
                <Typography>
                  {t('CacheTorrent.storageUsage', {
                    used: formatCacheSize(manualCacheUsed),
                    capacity: formatCacheSize(diskCapacity),
                  })}
                </Typography>
                <Typography variant='body2'>{t('CacheTorrent.evictionPolicy')}</Typography>
                {(selectionTooLarge || torrentTooLarge) && (
                  <Typography className='manual-cache-warning' role='status'>
                    {t(selectionTooLarge ? 'CacheTorrent.selectionTooLarge' : 'CacheTorrent.torrentTooLarge')}
                  </Typography>
                )}
                {evictedCacheBytes > 0 && (
                  <Typography className='manual-cache-warning' role='status'>
                    {t('CacheTorrent.evicted', {
                      size: formatCacheSize(evictedCacheBytes),
                    })}
                  </Typography>
                )}
                {cacheTarget > 0 && (
                  <div>
                    <LinearProgress
                      variant='determinate'
                      value={Math.min(100, (cacheLoaded / cacheTarget) * 100)}
                      aria-label={t('CacheTorrent.progress')}
                      aria-valuetext={cacheProgressLabel}
                    />
                    <Typography>{cacheProgressLabel}</Typography>
                  </div>
                )}
                {cachedBytes > 0 && (
                  <Typography>
                    {t('CacheTorrent.cachedSize', {
                      size: formatCacheSize(cachedBytes),
                    })}
                  </Typography>
                )}
                {cacheRequestError && (
                  <Typography color='error' role='alert'>
                    {t(
                      isClearRequest
                        ? 'CacheTorrent.clearError'
                        : cacheFeedback?.action === 'move'
                        ? 'CacheTorrent.moveError'
                        : 'CacheTorrent.error',
                    )}
                    {cacheRequestError.response?.data?.error && ` (${cacheRequestError.response.data.error})`}
                  </Typography>
                )}
                {!cacheRequestError && diskCacheError && (
                  <Typography color='error' role='alert'>
                    {t('CacheTorrent.jobError', { message: diskCacheError })}
                  </Typography>
                )}
                {cacheRequestSucceeded && isClearRequest && (
                  <Typography role='status'>{t('CacheTorrent.cleared')}</Typography>
                )}
                {cacheRequestSucceeded &&
                  cacheFeedback.action === 'preload' &&
                  !cacheRunning &&
                  !cacheTarget &&
                  !diskCacheError && <Typography role='status'>{t('CacheTorrent.requested')}</Typography>}
              </ManualCacheSection>
            </CacheSection>

            <TorrentFilesSection>
              <SectionTitle mb={20}>{t('TorrentContent')}</SectionTitle>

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
                  onCacheFile={cacheFile}
                  onMoveFile={moveCacheFile}
                  clearingCache={clearingCache}
                  cacheLabels={cacheLabels}
                  manualFileBytes={ManualFileBytes}
                  queuedCachePositions={queuedCachePositions}
                  pendingCacheRequests={pendingCacheRequests}
                  manualCapacity={diskCapacity}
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
                    viewedFileList={viewedFileList}
                    selectedSeason={selectedSeason}
                    seasonAmount={seasonAmount}
                    onCacheFile={cacheFile}
                    onMoveFile={moveCacheFile}
                    clearingCache={clearingCache}
                    cacheLabels={cacheLabels}
                    manualFileBytes={ManualFileBytes}
                    queuedCachePositions={queuedCachePositions}
                    pendingCacheRequests={pendingCacheRequests}
                    manualCapacity={diskCapacity}
                  />
                </>
              )}
            </TorrentFilesSection>
          </DialogContentGrid>
        )}
      </div>
      <Dialog open={isClearCacheOpen} onClose={closeClearCache} aria-labelledby={`clear-manual-cache-title-${hash}`}>
        <DialogTitle id={`clear-manual-cache-title-${hash}`}>{t('CacheTorrent.confirmClear')}</DialogTitle>
        <DialogActions>
          <Button variant='outlined' color='secondary' onClick={closeClearCache} autoFocus>
            {t('Cancel')}
          </Button>
          <Button
            variant='contained'
            color='secondary'
            onClick={() => {
              closeClearCache()
              requestManualCache({ action: 'clear' })
            }}
          >
            {t('OK')}
          </Button>
        </DialogActions>
      </Dialog>
    </>
  )
}
