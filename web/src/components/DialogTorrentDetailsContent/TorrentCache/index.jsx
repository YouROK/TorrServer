import Measure from 'react-measure'
import { useState, memo, useRef, useEffect, useContext, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import isEqual from 'lodash/isEqual'
import { DarkModeContext } from 'components/App'
import { THEME_MODES } from 'style/materialUISetup'

import { useCreateCacheMap } from '../customHooks'
import getShortCacheMap from './getShortCacheMap'
import fitCacheMap from './fitCacheMap'
import { ManualDiskLegend, SnakeWrapper, ScrollNotification } from './style'
import { createGradient, diskMarkerColors, snakeSettings } from './snakeSettings'

const MAX_SHRINK = 256

const TorrentCache = ({ cache, isMini, isSnakeDebugMode }) => {
  const { t } = useTranslation()
  const [dimensions, setDimensions] = useState({ width: 0, height: 0 })
  const { width } = dimensions
  const canvasRef = useRef(null)
  const ctxRef = useRef(null)
  // grows every time the browser rejects the canvas, so the map is drawn with fewer (merged) cells
  const [shrink, setShrink] = useState(1)
  const cacheMap = useCreateCacheMap(cache)
  const settingsTarget = isMini ? 'mini' : 'default'
  const { isDarkMode } = useContext(DarkModeContext)
  const theme = isDarkMode ? THEME_MODES.DARK : THEME_MODES.LIGHT
  const diskMarkerColor = diskMarkerColors[theme]
  const { Capacity, PiecesLength, PiecesCount } = cache

  const {
    readerColor,
    rangeColor,
    borderWidth,
    pieceSize,
    gapBetweenPieces,
    backgroundColor,
    borderColor,
    cacheMaxHeight,
    completeColor,
  } = snakeSettings[theme][settingsTarget]

  const canvasWidth = isMini ? width * 0.93 : width

  const pieceSizeWithGap = pieceSize + gapBetweenPieces
  const piecesInOneRow = Math.floor(canvasWidth / pieceSizeWithGap)

  const source = useMemo(() => {
    // There can't be more blocks than pieces in the torrent, even if the cache is bigger than the torrent.
    const preloadPiecesAmount = Math.min(Math.round(Capacity / PiecesLength - 1), PiecesCount)
    const cells = isMini ? getShortCacheMap({ cacheMap, preloadPiecesAmount, piecesInOneRow }) : cacheMap
    return fitCacheMap({ source: cells, piecesInOneRow, pieceSizeWithGap, canvasWidth, shrink })
  }, [Capacity, PiecesLength, PiecesCount, cacheMap, isMini, piecesInOneRow, pieceSizeWithGap, canvasWidth, shrink])
  const startingXPoint = Math.ceil((canvasWidth - pieceSizeWithGap * piecesInOneRow) / 2) // needed to center grid
  const height = piecesInOneRow > 0 ? Math.ceil(source.length / piecesInOneRow) * pieceSizeWithGap : 0

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvasWidth || !height) {
      canvas.width = 0
      canvas.height = 0
      ctxRef.current = null
      return
    }

    canvas.width = canvasWidth
    canvas.height = height
    ctxRef.current = canvas.getContext('2d')

    try {
      // a canvas that is too big for the browser throws "Canvas is already in error state" on the first draw call
      ctxRef.current.translate(0, 0)
      ctxRef.current.setTransform(1, 0, 0, 1, 0, 0)
    } catch (_) {
      // retry with a smaller map on a fresh canvas instead of crashing the whole app
      ctxRef.current = null
      setShrink(current => (current < MAX_SHRINK ? current * 2 : current))
    }
  }, [canvasRef, height, canvasWidth, shrink])

  useEffect(() => {
    const ctx = ctxRef.current
    if (!ctx || !height) return

    ctx.clearRect(0, 0, canvasWidth, height)

    source.forEach(({ percentage, priority, isReader, isReaderRange, isOnDisk }, i) => {
      const inProgress = percentage > 0 && percentage < 100
      const isCompleted = percentage === 100
      const currentRow = i % piecesInOneRow
      const currentColumn = Math.floor(i / piecesInOneRow)
      const fixBlurStroke = borderWidth % 2 === 0 ? 0 : 0.5
      const requiredFix = Math.ceil(borderWidth / 2) + 1 + fixBlurStroke
      const x = currentRow * pieceSize + currentRow * gapBetweenPieces + startingXPoint + requiredFix
      const y = currentColumn * pieceSize + currentColumn * gapBetweenPieces + requiredFix

      ctx.lineWidth = borderWidth
      ctx.fillStyle = inProgress
        ? createGradient(ctx, percentage, theme, settingsTarget)
        : isCompleted
        ? completeColor
        : backgroundColor
      ctx.strokeStyle = isReader
        ? readerColor
        : inProgress || isCompleted
        ? completeColor
        : isReaderRange
        ? rangeColor
        : borderColor

      ctx.translate(x, y)
      ctx.fillRect(0, 0, pieceSize, pieceSize)
      ctx.strokeRect(0, 0, pieceSize, pieceSize)
      if (isOnDisk) {
        const markerSize = Math.ceil(pieceSize / 3)
        ctx.fillStyle = diskMarkerColor
        ctx.fillRect(pieceSize - markerSize - borderWidth, borderWidth, markerSize, markerSize)
      }
      ctx.setTransform(1, 0, 0, 1, 0, 0)

      if (isSnakeDebugMode && priority > 0) {
        let info = ''
        if (priority === 1) info = ''
        else if (priority === 2) info = 'H'
        else if (priority === 3) info = 'R'
        else if (priority === 4) info = 'N'
        else if (priority === 5) info = 'A'
        ctx.font = isMini ? '13px monospace' : '10px monospace'
        const xpad = isMini ? pieceSize * 0.35 : pieceSize * 0.29
        const ypad = isMini ? pieceSize * 0.69 : pieceSize * 0.78
        ctx.fillStyle = 'black'
        ctx.fillText(info, x + xpad, y + ypad)
      }
    })
  }, [
    shrink,
    cacheMap,
    height,
    canvasWidth,
    piecesInOneRow,
    startingXPoint,
    pieceSize,
    gapBetweenPieces,
    source,
    backgroundColor,
    borderColor,
    borderWidth,
    settingsTarget,
    completeColor,
    diskMarkerColor,
    readerColor,
    rangeColor,
    isMini,
    theme,
    isSnakeDebugMode,
  ])

  return (
    <Measure bounds onResize={({ bounds }) => setDimensions(bounds)}>
      {({ measureRef }) => (
        <div style={{ display: 'flex', flexDirection: 'column' }} ref={measureRef}>
          <SnakeWrapper themeType={theme} isMini={isMini}>
            <canvas key={shrink} ref={canvasRef} />
          </SnakeWrapper>

          {height > 0 && source.some(({ isOnDisk }) => isOnDisk) && (
            <ManualDiskLegend>
              <span aria-hidden='true' style={{ backgroundColor: diskMarkerColor }} />
              {t('CacheTorrent.diskMapLegend')}
            </ManualDiskLegend>
          )}

          {isMini && height >= cacheMaxHeight && <ScrollNotification>{t('ScrollDown')}</ScrollNotification>}
        </div>
      )}
    </Measure>
  )
}

export default memo(
  TorrentCache,
  (prev, next) =>
    prev.isMini === next.isMini &&
    prev.isSnakeDebugMode === next.isSnakeDebugMode &&
    prev.cache.Capacity === next.cache.Capacity &&
    prev.cache.PiecesLength === next.cache.PiecesLength &&
    prev.cache.PiecesCount === next.cache.PiecesCount &&
    isEqual(prev.cache.Pieces, next.cache.Pieces) &&
    isEqual(prev.cache.Readers, next.cache.Readers) &&
    isEqual(prev.cache.ManualPieces, next.cache.ManualPieces),
)
