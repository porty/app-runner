import { useCallback, useEffect, useMemo, useState, type ChangeEvent } from 'react'
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  MenuItem,
  Stack,
  Tab,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tabs,
  TextField,
  Tooltip,
  Typography,
} from '@mui/material'
import {
  AddRounded,
  ChevronRightRounded,
  ExpandMoreRounded,
  RefreshRounded,
  UploadFileRounded,
} from '@mui/icons-material'
import { Link } from 'react-router-dom'

import {
  downloadStorageFile,
  listStorage,
  listVMs,
  uploadStorageFiles,
  type StorageNode,
  type StorageRoot,
  type StorageRootName,
  type VirtualMachine,
} from './api'
import { monoFont } from './theme'
import { Mono, PageHeader, RowButton } from './ui'

type UploadMethod = 'device' | 'url'
type StorageUse = { vm: VirtualMachine; label: string }
type StorageUses = Record<string, StorageUse[]>
const visibleConsumers = 3

function formatSize(bytes = 0): string {
  if (bytes < 1024) return `${bytes} B`
  const units = ['KiB', 'MiB', 'GiB', 'TiB']
  let value = bytes
  let unit = -1
  do {
    value /= 1024
    unit += 1
  } while (value >= 1024 && unit < units.length - 1)
  return `${value.toFixed(value >= 10 ? 1 : 2)} ${units[unit]}`
}

function formatModified(value?: string): string {
  if (!value) return ''
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleString()
}

function countFiles(entries: StorageNode[]): number {
  return entries.reduce((total, entry) => total + (entry.kind === 'directory' ? countFiles(entry.children ?? []) : 1), 0)
}

function sumBytes(entries: StorageNode[]): number {
  return entries.reduce((total, entry) => total + (entry.kind === 'directory' ? sumBytes(entry.children ?? []) : entry.size_bytes ?? 0), 0)
}

function collectDirectories(entries: StorageNode[], result: StorageNode[] = []): StorageNode[] {
  entries.forEach((entry) => {
    if (entry.kind === 'directory') {
      result.push(entry)
      collectDirectories(entry.children ?? [], result)
    }
  })
  return result
}

function storageUseKey(root: StorageRootName, path: string): string {
  return `${root}:${path.replace(/^\.\//, '')}`
}

function storageUsesByPath(virtualMachines: VirtualMachine[]): StorageUses {
  const uses: StorageUses = {}
  const add = (root: StorageRootName, path: string, vm: VirtualMachine, label: string) => {
    if (!path) return
    const key = storageUseKey(root, path)
    uses[key] = [...(uses[key] ?? []), { vm, label }]
  }
  for (const vm of virtualMachines) {
    ;(vm.disks ?? []).forEach((disk, index) => {
      add('disk', `${vm.id}-${disk.id}.qcow2`, vm, index === 0 ? 'Boot disk' : 'Disk')
      add('iso', disk.source_image ?? '', vm, 'Cloud image')
    })
    for (const cdrom of vm.cdroms ?? []) add('iso', cdrom.iso_name ?? '', vm, 'CD-ROM')
  }
  return uses
}

function StorageConsumers({ consumers }: { consumers: StorageUse[] }) {
  if (consumers.length === 0) return <Box component="span" sx={{ color: 'text.secondary' }}>—</Box>
  const shown = consumers.slice(0, visibleConsumers)
  const remaining = consumers.slice(visibleConsumers)
  return (
    <Stack direction="row" spacing={0.5} sx={{ alignItems: 'center' }}>
      {shown.map((consumer) => (
        <Tooltip key={`${consumer.vm.id}-${consumer.label}`} title={consumer.label}>
          <Chip component={Link} to={`/compute/virtual-machines/${consumer.vm.id}/settings`} clickable label={consumer.vm.name} sx={{ fontFamily: monoFont, fontSize: 11 }} />
        </Tooltip>
      ))}
      {remaining.length > 0 && (
        <Tooltip title={remaining.map((consumer) => `${consumer.vm.name} · ${consumer.label}`).join('\n')}>
          <Chip label={`+${remaining.length}`} />
        </Tooltip>
      )}
    </Stack>
  )
}

function StorageEntry({ entry, root, depth, uses }: { entry: StorageNode; root: StorageRootName; depth: number; uses: StorageUses }) {
  const directory = entry.kind === 'directory'
  const [open, setOpen] = useState(false)
  const children = entry.children ?? []
  const canCreateVM = root === 'iso' && !directory && /\.(?:iso|img|qcow2)$/i.test(entry.name)
  const createVMSearch = new URLSearchParams({ tab: 'storage', source_root: root, source_path: entry.path }).toString()
  const consumers = uses[storageUseKey(root, entry.path)] ?? []
  const kind = directory ? 'Folder' : root === 'disk' ? 'Guest disk' : /\.iso$/i.test(entry.name) ? 'Installer ISO' : /\.(?:img|qcow2|raw)$/i.test(entry.name) ? 'Cloud image' : 'File'

  return (
    <>
      <TableRow
        hover
        onClick={directory ? () => setOpen((value) => !value) : undefined}
        sx={{ cursor: directory ? 'pointer' : 'default' }}
      >
        <TableCell sx={{ pl: `${20 + depth * 18}px`, maxWidth: 520, overflow: 'hidden', textOverflow: 'ellipsis' }} title={entry.path}>
          <Stack direction="row" spacing={0.75} sx={{ alignItems: 'center', minWidth: 0 }}>
            <Box sx={{ width: 16, display: 'grid', placeItems: 'center', color: 'text.secondary', flexShrink: 0, '& svg': { fontSize: 16 } }}>
              {directory && (open ? <ExpandMoreRounded /> : <ChevronRightRounded />)}
            </Box>
            {directory
              ? <RowButton onClick={() => setOpen((value) => !value)} aria-expanded={open} aria-label={`${open ? 'Collapse' : 'Expand'} folder ${entry.name}`}>
                  <Box component="span" sx={{ fontWeight: 500 }}>{entry.name}/</Box><Box component="span" sx={{ color: 'text.secondary', fontSize: 12 }}>{children.length} {children.length === 1 ? 'item' : 'items'}</Box>
                </RowButton>
              : <Mono sx={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{entry.name}</Mono>}
          </Stack>
        </TableCell>
        <TableCell sx={{ color: 'text.secondary' }}>{kind}</TableCell>
        <TableCell align="right">{directory ? '' : formatSize(entry.size_bytes)}</TableCell>
        <TableCell sx={{ color: 'text.secondary', display: { xs: 'none', lg: 'table-cell' } }}>{directory ? '' : formatModified(entry.modified_at)}</TableCell>
        <TableCell>{!directory && <StorageConsumers consumers={consumers} />}</TableCell>
        <TableCell align="right" sx={{ pr: 2.5 }}>
          {canCreateVM && (
            <Button component={Link} to={`/compute/virtual-machines/new?${createVMSearch}`} size="small" startIcon={<AddRounded />}>
              Create VM
            </Button>
          )}
        </TableCell>
      </TableRow>
      {directory && open && (children.length > 0 ? children.map((child) => (
        <StorageEntry key={child.path} entry={child} root={root} depth={depth + 1} uses={uses} />
      )) : (
        <TableRow><TableCell colSpan={6} sx={{ pl: `${54 + depth * 18}px`, color: 'text.secondary' }}>Empty folder</TableCell></TableRow>
      ))}
    </>
  )
}

const rootDetails: Record<StorageRootName, { title: string; empty: string }> = {
  iso: { title: 'ISO images', empty: 'No installer ISOs or cloud images yet. Add files to download or upload one.' },
  disk: { title: 'Disk images', empty: 'No guest disks yet. They appear here when you create a virtual machine.' },
}

export default function StoragePage({ root: pageRoot }: { root: StorageRootName }) {
  const [roots, setRoots] = useState<StorageRoot[]>([])
  const [virtualMachines, setVirtualMachines] = useState<VirtualMachine[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [dialogOpen, setDialogOpen] = useState(false)
  const [method, setMethod] = useState<UploadMethod>('device')
  const [targetRoot, setTargetRoot] = useState<StorageRootName>('iso')
  const [targetDirectory, setTargetDirectory] = useState('')
  const [files, setFiles] = useState<File[]>([])
  const [sourceURL, setSourceURL] = useState('')
  const [filename, setFilename] = useState('')
  const [error, setError] = useState('')
  const [success, setSuccess] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [loadedRoots, loadedVirtualMachines] = await Promise.all([listStorage(), listVMs()])
      setRoots(loadedRoots)
      setVirtualMachines(loadedVirtualMachines)
      setError('')
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'Storage could not be loaded')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const directories = useMemo(() => {
    const root = roots.find((candidate) => candidate.name === targetRoot)
    return root ? collectDirectories(root.entries) : []
  }, [roots, targetRoot])
  const uses = useMemo(() => storageUsesByPath(virtualMachines), [virtualMachines])

  const openUpload = () => {
    setMethod('device')
    setTargetRoot(pageRoot)
    setTargetDirectory('')
    setFiles([])
    setSourceURL('')
    setFilename('')
    setError('')
    setDialogOpen(true)
  }

  const selectFiles = (event: ChangeEvent<HTMLInputElement>) => {
    setFiles(Array.from(event.target.files ?? []))
    event.target.value = ''
  }

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      if (method === 'device') {
        const uploaded = await uploadStorageFiles(targetRoot, targetDirectory, files)
        setSuccess(`${uploaded.length} ${uploaded.length === 1 ? 'file' : 'files'} uploaded to ${targetRoot}/${targetDirectory}`)
      } else {
        const downloaded = await downloadStorageFile({
          root: targetRoot,
          directory: targetDirectory,
          url: sourceURL.trim(),
          filename: filename.trim() || undefined,
        })
        setSuccess(`${downloaded.name} downloaded to ${targetRoot}/${targetDirectory}`)
      }
      setDialogOpen(false)
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'The file could not be added')
    } finally {
      setBusy(false)
    }
  }

  const valid = method === 'device' ? files.length > 0 : /^https?:\/\//i.test(sourceURL.trim())

  const root = roots.find((candidate) => candidate.name === pageRoot)
  const entries = root?.entries ?? []
  const fileCount = countFiles(entries)
  const totalBytes = sumBytes(entries)

  return (
    <>
      <PageHeader
        title={rootDetails[pageRoot].title}
        context={root ? <><Mono>{pageRoot}/</Mono> · {fileCount} file{fileCount === 1 ? '' : 's'} · {formatSize(totalBytes)}</> : undefined}
        actions={
          <>
            <Button onClick={() => void load()} disabled={loading} startIcon={<RefreshRounded />}>Refresh</Button>
            <Button variant="contained" color="primary" onClick={openUpload} startIcon={<UploadFileRounded />}>Add files</Button>
          </>
        }
      />

      {(error && !dialogOpen) || success ? (
        <Stack spacing={1} sx={{ px: 2.5, pt: 1.5 }}>
          {error && !dialogOpen && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
          {success && <Alert severity="success" onClose={() => setSuccess('')}>{success}</Alert>}
        </Stack>
      ) : null}

      {loading && roots.length === 0 ? (
        <Box sx={{ minHeight: 240, display: 'grid', placeItems: 'center' }}><CircularProgress size={22} /></Box>
      ) : (
        <TableContainer sx={{ borderRadius: 0 }}>
          <Table className="dense" aria-label={`${rootDetails[pageRoot].title} files`}>
            <TableHead>
              <TableRow>
                <TableCell sx={{ pl: 2.5 }}>Name</TableCell>
                <TableCell>Type</TableCell>
                <TableCell align="right">Size</TableCell>
                <TableCell sx={{ display: { xs: 'none', lg: 'table-cell' } }}>Modified</TableCell>
                <TableCell>Used by</TableCell>
                <TableCell />
              </TableRow>
            </TableHead>
            <TableBody>
              {entries.map((entry) => <StorageEntry key={entry.path} entry={entry} root={pageRoot} depth={0} uses={uses} />)}
              {entries.length === 0 && (
                <TableRow><TableCell colSpan={6} align="center" sx={{ py: 6, height: 'auto', color: 'text.secondary' }}>{rootDetails[pageRoot].empty}</TableCell></TableRow>
              )}
            </TableBody>
          </Table>
        </TableContainer>
      )}

      <Dialog open={dialogOpen} onClose={busy ? undefined : () => setDialogOpen(false)} fullWidth maxWidth="sm">
        <DialogTitle>Add files</DialogTitle>
        <DialogContent sx={{ px: 0 }}>
          <Tabs
            value={method}
            onChange={(_event, value: UploadMethod) => { setMethod(value); setError('') }}
            variant="fullWidth"
            sx={{ borderBottom: 1, borderColor: 'divider', mb: 3 }}
          >
            <Tab value="device" label="From this device" />
            <Tab value="url" label="From a URL" />
          </Tabs>
          <Stack spacing={2.5} sx={{ px: 3 }}>
            {error && <Alert severity="error" onClose={() => setError('')}>{error}</Alert>}
            <Stack direction={{ xs: 'column', sm: 'row' }} spacing={2}>
              <TextField
                select
                fullWidth
                label="Storage root"
                value={targetRoot}
                onChange={(event) => {
                  setTargetRoot(event.target.value as StorageRootName)
                  setTargetDirectory('')
                }}
              >
                <MenuItem value="iso">iso/ — ISO images</MenuItem>
                <MenuItem value="disk">disk/ — Disk images</MenuItem>
              </TextField>
              <TextField
                select
                fullWidth
                label="Destination"
                value={targetDirectory}
                onChange={(event) => setTargetDirectory(event.target.value)}
              >
                <MenuItem value="">{targetRoot}/</MenuItem>
                {directories.map((directory) => (
                  <MenuItem key={directory.path} value={directory.path}>{targetRoot}/{directory.path}/</MenuItem>
                ))}
              </TextField>
            </Stack>

            {method === 'device' ? (
              <Box>
                <Button component="label" variant="outlined" startIcon={<UploadFileRounded />}>
                  Choose files
                  <Box component="input" type="file" multiple hidden onChange={selectFiles} />
                </Button>
                <Typography variant="body2" color="text.secondary" sx={{ mt: 1.5 }}>
                  {files.length === 0
                    ? 'Select one or more files to upload from your browser.'
                    : files.map((file) => file.name).join(', ')}
                </Typography>
              </Box>
            ) : (
              <>
                <TextField
                  label="File URL"
                  type="url"
                  value={sourceURL}
                  onChange={(event) => setSourceURL(event.target.value)}
                  placeholder="https://example.com/image.iso"
                  helperText="The App Runner host downloads the file directly."
                  fullWidth
                  autoFocus
                />
                <TextField
                  label="Filename (optional)"
                  value={filename}
                  onChange={(event) => setFilename(event.target.value)}
                  placeholder="Inferred from the URL"
                  fullWidth
                />
              </>
            )}
          </Stack>
        </DialogContent>
        <DialogActions sx={{ px: 3, py: 2.5 }}>
          <Button onClick={() => setDialogOpen(false)} disabled={busy}>Cancel</Button>
          <Button variant="contained" onClick={() => void submit()} disabled={busy || !valid}>
            {busy ? (method === 'device' ? 'Uploading…' : 'Downloading…') : (method === 'device' ? 'Upload' : 'Download')}
          </Button>
        </DialogActions>
      </Dialog>
    </>
  )
}
