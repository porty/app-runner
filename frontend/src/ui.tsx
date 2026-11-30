import type { MouseEvent, ReactNode } from 'react'
import { Box, ButtonBase, Typography, type SxProps, type Theme } from '@mui/material'

import { monoFont } from './theme'

// Monospace is reserved for values someone might copy: names, addresses,
// MACs, paths and commands. Labels and captions stay in Inter.
export function Mono({ children, muted, sx }: { children: ReactNode; muted?: boolean; sx?: SxProps<Theme> }) {
  return (
    <Box
      component="span"
      sx={[
        { fontFamily: monoFont, fontSize: '0.96em', fontVariantNumeric: 'tabular-nums', color: muted ? 'text.secondary' : 'inherit' },
        ...(Array.isArray(sx) ? sx : [sx]),
      ]}
    >
      {children}
    </Box>
  )
}

export type DotTone = 'ok' | 'warn' | 'error' | 'off' | 'accent'

export function StatusDot({ tone, label }: { tone: DotTone; label?: ReactNode }) {
  return (
    <Box component="span" sx={{ display: 'inline-flex', alignItems: 'center', gap: '7px', whiteSpace: 'nowrap' }}>
      <Box
        component="span"
        sx={(theme) => {
          const t = theme.tokens
          const colour = { ok: t.ok, warn: t.warn, error: t.error, off: t.faint, accent: t.accent }[tone]
          return {
            width: 7,
            height: 7,
            borderRadius: '50%',
            flexShrink: 0,
            background: tone === 'off' ? 'transparent' : colour,
            border: tone === 'off' ? `1.5px solid ${colour}` : 'none',
            boxShadow: tone === 'ok' ? `0 0 0 3px ${colour}22` : 'none',
          }
        }}
      />
      {label}
    </Box>
  )
}

// The header row of the inset panel: title · muted context, actions on the right.
export function PageHeader({ title, context, actions }: { title: ReactNode; context?: ReactNode; actions?: ReactNode }) {
  return (
    <Box
      sx={{
        minHeight: 52,
        px: 2.5,
        py: 1,
        display: 'flex',
        alignItems: 'center',
        gap: 1.5,
        flexWrap: 'wrap',
        borderBottom: 1,
        borderColor: 'divider',
      }}
    >
      <Typography component="h1" sx={{ fontSize: 14.5, fontWeight: 600, letterSpacing: '-0.01em', whiteSpace: 'nowrap' }}>
        {title}
      </Typography>
      {context && (
        <Typography component="span" sx={{ color: 'text.secondary', fontSize: 13, minWidth: 0 }} noWrap>
          · {context}
        </Typography>
      )}
      <Box sx={{ ml: 'auto', display: 'flex', alignItems: 'center', gap: 1, flexWrap: 'wrap' }}>{actions}</Box>
    </Box>
  )
}

export interface Kpi {
  label: string
  value: ReactNode
  unit?: ReactNode
  detail?: ReactNode
  meter?: number
}

export function KpiStrip({ items }: { items: Kpi[] }) {
  return (
    <Box
      sx={{
        display: 'grid',
        gridTemplateColumns: { xs: 'repeat(2, minmax(0, 1fr))', md: `repeat(${items.length}, minmax(0, 1fr))` },
        borderBottom: 1,
        borderColor: 'divider',
      }}
    >
      {items.map((item, index) => (
        <Box
          key={item.label}
          sx={{
            px: 2.5,
            py: 1.5,
            borderLeft: { xs: index % 2 === 0 ? 0 : 1, md: index === 0 ? 0 : 1 },
            borderColor: 'divider',
            minWidth: 0,
          }}
        >
          <Typography sx={{ fontSize: 12, color: 'text.secondary' }} noWrap>{item.label}</Typography>
          <Box sx={{ display: 'flex', alignItems: 'baseline', gap: 0.5, mt: 0.25 }}>
            <Typography sx={{ fontSize: 20, fontWeight: 600, letterSpacing: '-0.02em', fontVariantNumeric: 'tabular-nums' }}>{item.value}</Typography>
            {item.unit && <Typography sx={{ fontSize: 12.5, color: 'text.secondary' }}>{item.unit}</Typography>}
          </Box>
          {item.meter !== undefined && (
            <Box sx={{ mt: 0.75, height: 3, borderRadius: 2, bgcolor: 'divider', overflow: 'hidden' }}>
              <Box sx={{ width: `${Math.max(0, Math.min(1, item.meter)) * 100}%`, height: '100%', bgcolor: 'primary.main' }} />
            </Box>
          )}
          {item.detail && <Typography sx={{ fontSize: 11.5, color: 'text.secondary', mt: 0.5 }} noWrap>{item.detail}</Typography>}
        </Box>
      ))}
    </Box>
  )
}

export interface FilterOption<T extends string> {
  value: T
  label: string
  count?: number
}

export function FilterTabs<T extends string>({ options, value, onChange }: { options: FilterOption<T>[]; value: T; onChange: (value: T) => void }) {
  return (
    <Box sx={{ display: 'flex', gap: 0.75, flexWrap: 'wrap' }} role="tablist">
      {options.map((option) => {
        const on = option.value === value
        return (
          <ButtonBase
            key={option.value}
            role="tab"
            aria-selected={on}
            onClick={() => onChange(option.value)}
            sx={(theme) => ({
              height: 26,
              px: 1.25,
              gap: 0.75,
              borderRadius: '5px',
              fontSize: 12.5,
              fontFamily: 'inherit',
              border: `1px solid ${on ? theme.tokens.borderStrong : 'transparent'}`,
              background: on ? theme.tokens.hover : 'transparent',
              color: on ? theme.tokens.text : theme.tokens.muted,
              '&:hover': { color: theme.tokens.text },
            })}
          >
            {option.label}
            {option.count !== undefined && <Box component="span" sx={{ color: 'text.secondary', fontVariantNumeric: 'tabular-nums' }}>{option.count}</Box>}
          </ButtonBase>
        )
      })}
    </Box>
  )
}

// A bordered key/value grid used in inspectors.
export function KeyValues({ rows }: { rows: Array<[string, ReactNode]> }) {
  return (
    <Box
      sx={(theme) => ({
        border: `1px solid ${theme.tokens.border}`,
        borderRadius: '7px',
        background: theme.tokens.raised,
        display: 'grid',
        gridTemplateColumns: 'minmax(96px, auto) 1fr',
        fontSize: 12.5,
        '& > *': { px: 1.5, py: 0.875, borderTop: `1px solid ${theme.tokens.border}`, minWidth: 0, overflowWrap: 'anywhere' },
        '& > :nth-of-type(-n+2)': { borderTop: 0 },
        '& > :nth-of-type(odd)': { color: theme.tokens.muted },
      })}
    >
      {rows.map(([key, value]) => [<Box key={`${key}-k`}>{key}</Box>, <Box key={`${key}-v`}>{value}</Box>])}
    </Box>
  )
}

export function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <Box sx={{ mt: 2.5 }}>
      <Box sx={{ display: 'flex', alignItems: 'center', mb: 1 }}>
        <Typography sx={{ fontSize: 12.5, fontWeight: 600 }}>{title}</Typography>
        <Box sx={{ ml: 'auto' }}>{action}</Box>
      </Box>
      {children}
    </Box>
  )
}

// The right-hand inspector column inside the panel.
// RowButton is the keyboard-reachable control for a clickable table row:
// an unstyled native button in the row's first cell, so Tab and Enter or
// Space reach what a mouse click on the row does.
export function RowButton({ children, onClick, sx, ...aria }: {
  children: ReactNode
  onClick: () => void
  sx?: SxProps<Theme>
  'aria-label'?: string
  'aria-pressed'?: boolean
  'aria-expanded'?: boolean
}) {
  return (
    <Box
      component="button"
      type="button"
      onClick={(event: MouseEvent) => {
        event.stopPropagation()
        onClick()
      }}
      {...aria}
      sx={[
        {
          all: 'unset', cursor: 'pointer', display: 'inline-flex', alignItems: 'center', gap: 0.75, maxWidth: '100%', minWidth: 0,
          borderRadius: 0.5, '&:focus-visible': { outline: 2, outlineColor: 'primary.main', outlineOffset: 2 },
        },
        ...(Array.isArray(sx) ? sx : [sx]),
      ]}
    >
      {children}
    </Box>
  )
}

export function Inspector({ children }: { children: ReactNode }) {
  return (
    <Box
      component="aside"
      sx={{
        width: { xs: '100%', lg: 320 },
        flexShrink: 0,
        borderLeft: { xs: 0, lg: 1 },
        borderTop: { xs: 1, lg: 0 },
        borderColor: 'divider',
        p: 2.5,
        overflowY: 'auto',
      }}
    >
      {children}
    </Box>
  )
}
