import { memo, useMemo, useState } from 'react'
import { Button, IconButton, Menu, MenuItem } from '@material-ui/core'
import ChevronRightIcon from '@material-ui/icons/ChevronRight'
import ExpandMoreIcon from '@material-ui/icons/ExpandMore'
import FileCopyOutlinedIcon from '@material-ui/icons/FileCopyOutlined'
import FolderIcon from '@material-ui/icons/Folder'
import FolderOpenIcon from '@material-ui/icons/FolderOpen'
import GetAppIcon from '@material-ui/icons/GetApp'
import InsertDriveFileOutlinedIcon from '@material-ui/icons/InsertDriveFileOutlined'
import CopyToClipboard from 'react-copy-to-clipboard'
import { useTranslation } from 'react-i18next'
import { streamHost } from 'utils/Hosts'
import { humanizeSize } from 'utils/Utils'

import { TreeRow, TreeToolbar, TreeWrapper } from './style'
import FileCacheButton from '../FileCacheButton'

const byName = (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' })

// true when the user has selected text inside the element (e.g. dragged over a name to copy it)
const hasSelectionIn = element => {
  const selection = window.getSelection()
  return !!selection && !selection.isCollapsed && element.contains(selection.anchorNode)
}

const createDir = (name, path) => ({ name, path, dirs: new Map(), files: [], size: 0, count: 0 })

// builds directory tree from the flat file list (file_stats)
const buildTree = files => {
  const root = createDir('', '')

  files.forEach(({ id, path, length }) => {
    const size = length || 0
    const parts = (path || '').split(/[\\/]+/).filter(Boolean)
    const fileName = parts.pop() || String(id)

    let node = root
    node.size += size
    node.count += 1

    parts.forEach(part => {
      if (!node.dirs.has(part)) node.dirs.set(part, createDir(part, `${node.path}/${part}`))
      node = node.dirs.get(part)
      node.size += size
      node.count += 1
    })

    node.files.push({ id, name: fileName, size, path: [...parts, fileName].join('/') })
  })

  return root
}

// by default open first level and every chain of directories which contain nothing but one directory
const collectDefaultOpen = (node, parentOpen, depth, out) => {
  node.dirs.forEach(dir => {
    const open = depth === 0 || (parentOpen && node.dirs.size === 1 && node.files.length === 0)
    if (open) out.add(dir.path)
    collectDefaultOpen(dir, open, depth + 1, out)
  })
  return out
}

const collectDirPaths = (node, out = []) => {
  node.dirs.forEach(dir => {
    out.push(dir.path)
    collectDirPaths(dir, out)
  })
  return out
}

const flattenTree = (node, depth, isOpen, out = []) => {
  ;[...node.dirs.values()].sort(byName).forEach(dir => {
    const open = isOpen(dir)
    out.push({ type: 'dir', key: `d:${dir.path}`, depth, dir, open })
    if (open) flattenTree(dir, depth + 1, isOpen, out)
  })
  ;[...node.files].sort(byName).forEach(file => out.push({ type: 'file', key: `f:${file.id}`, depth, file }))
  return out
}

const AllFiles = memo(props => {
  const {
    files,
    hash,
    onCacheFile,
    onMoveFile,
    clearingCache,
    cacheLabels,
    manualFileBytes,
    queuedCachePositions,
    pendingCacheRequests,
    manualCapacity,
  } = props
  const { t } = useTranslation()
  // user choices: { [dirPath]: boolean }, everything else is opened/closed by default rules
  const [overrides, setOverrides] = useState({})
  // copy menu: { anchorEl, name, path } of the row it was opened for
  const [menu, setMenu] = useState(null)

  const tree = useMemo(() => buildTree(files || []), [files])
  const defaultOpen = useMemo(() => collectDefaultOpen(tree, true, 0, new Set()), [tree])
  const isOpen = dir => overrides[dir.path] ?? defaultOpen.has(dir.path)
  const rows = flattenTree(tree, 0, isOpen)

  const toggleDir = dir =>
    setOverrides(prev => ({ ...prev, [dir.path]: !(prev[dir.path] ?? defaultOpen.has(dir.path)) }))
  const setAll = value => setOverrides(Object.fromEntries(collectDirPaths(tree).map(path => [path, value])))

  const getFileLink = (name, id) => `${streamHost()}/${encodeURIComponent(name)}?link=${hash}&index=${id}&play`

  const closeMenu = () => setMenu(null)
  const openMenu = (e, name, path) => {
    e.stopPropagation()
    setMenu({ anchorEl: e.currentTarget, name, path })
  }

  const copyTitle = `${t('CopyName')} / ${t('CopyPath')}`
  const renderCopyButton = (name, path) => (
    <IconButton size='small' title={copyTitle} aria-label={copyTitle} onClick={e => openMenu(e, name, path)}>
      <FileCopyOutlinedIcon />
    </IconButton>
  )

  const formatSize = size => humanizeSize(size) || `0 ${t('B')}`

  if (!files?.length) return null

  return (
    <>
      <TreeToolbar>
        <div className='tree-summary'>
          {files.length} / {formatSize(tree.size)}
        </div>
        {tree.dirs.size > 0 && (
          <div className='tree-buttons'>
            <Button onClick={() => setAll(true)} variant='outlined' color='primary' size='small'>
              {t('ExpandAll')}
            </Button>
            <Button onClick={() => setAll(false)} variant='outlined' color='primary' size='small'>
              {t('CollapseAll')}
            </Button>
          </div>
        )}
      </TreeToolbar>

      <TreeWrapper role='tree'>
        {rows.map(row => {
          const indent = { paddingLeft: 12 + row.depth * 20 }

          if (row.type === 'dir') {
            const { dir, open } = row
            return (
              <TreeRow
                key={row.key}
                isDir
                role='treeitem'
                aria-expanded={open}
                tabIndex={0}
                style={indent}
                onClick={e => {
                  if (!hasSelectionIn(e.currentTarget)) toggleDir(dir)
                }}
                onKeyDown={e => {
                  if (e.target !== e.currentTarget) return
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault()
                    toggleDir(dir)
                  }
                }}
              >
                {open ? <ExpandMoreIcon /> : <ChevronRightIcon />}
                {open ? <FolderOpenIcon /> : <FolderIcon />}
                <span className='tree-name' title={dir.name}>
                  {dir.name}
                </span>
                <span className='tree-count'>({dir.count})</span>
                <span className='tree-size'>{formatSize(dir.size)}</span>
                <span className='tree-actions'>
                  <span className='tree-action'>{renderCopyButton(dir.name, dir.path.slice(1))}</span>
                </span>
              </TreeRow>
            )
          }

          const { file } = row
          return (
            <TreeRow key={row.key} role='treeitem' style={{ ...indent, paddingLeft: indent.paddingLeft + 26 }}>
              <InsertDriveFileOutlinedIcon />
              <span className='tree-name' title={file.name}>
                {file.name}
              </span>
              <span className='tree-size'>{formatSize(file.size)}</span>
              <span className='tree-actions'>
                <span className='tree-action'>{renderCopyButton(file.name, file.path)}</span>
                <span className='tree-action tree-cache-action'>
                  <FileCacheButton
                    compact
                    fileId={file.id}
                    fileLength={file.size}
                    cachedBytes={manualFileBytes?.[file.id]}
                    onCacheFile={onCacheFile}
                    onMoveFile={onMoveFile}
                    queuePosition={queuedCachePositions?.[file.id]}
                    moving={pendingCacheRequests?.has(`move:${file.id}`)}
                    clearing={clearingCache}
                    manualCapacity={manualCapacity}
                    status={cacheLabels?.[file.id]}
                    disabled={clearingCache || Boolean(cacheLabels?.[file.id])}
                  />
                </span>
                <span className='tree-action'>
                  <IconButton
                    component='a'
                    href={getFileLink(file.name, file.id)}
                    download={file.name}
                    size='small'
                    title={t('Download')}
                    aria-label={t('Download')}
                  >
                    <GetAppIcon />
                  </IconButton>
                </span>
              </span>
            </TreeRow>
          )
        })}
      </TreeWrapper>

      <Menu anchorEl={menu?.anchorEl} open={!!menu} onClose={closeMenu}>
        <CopyToClipboard text={menu?.name ?? ''} onCopy={closeMenu}>
          <MenuItem>{t('CopyName')}</MenuItem>
        </CopyToClipboard>
        <CopyToClipboard text={menu?.path ?? ''} onCopy={closeMenu}>
          <MenuItem>{t('CopyPath')}</MenuItem>
        </CopyToClipboard>
      </Menu>
    </>
  )
})

export default AllFiles
