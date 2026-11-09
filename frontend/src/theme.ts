import { alpha, createTheme, type Theme } from '@mui/material'

export type ColourMode = 'light' | 'dark'

// Design tokens for the technical console look: a page background with one
// inset panel, Inter for every label and JetBrains Mono only for identifiers
// such as names, addresses, MACs, paths and commands.
export interface Tokens {
  page: string
  panel: string
  raised: string
  hover: string
  selected: string
  border: string
  borderStrong: string
  text: string
  muted: string
  faint: string
  accent: string
  accentText: string
  ok: string
  warn: string
  warnBg: string
  warnBorder: string
  error: string
  errorBg: string
  errorBorder: string
}

export const tokens: Record<ColourMode, Tokens> = {
  dark: {
    page: '#0E0E10',
    panel: '#141417',
    raised: '#18181C',
    hover: '#1A1A1F',
    selected: '#1A1C26',
    border: '#26262B',
    borderStrong: '#34343B',
    text: '#E7E7EA',
    muted: '#9D9DA6',
    faint: '#85858F',
    accent: '#7C9CFF',
    accentText: '#0E1220',
    ok: '#4ADE80',
    warn: '#F2B544',
    warnBg: '#1C170D',
    warnBorder: '#5A4316',
    error: '#F87171',
    errorBg: '#1E1415',
    errorBorder: '#5B2B2B',
  },
  light: {
    page: '#F3F3F5',
    panel: '#FFFFFF',
    raised: '#FAFAFB',
    hover: '#F5F5F7',
    selected: '#EEF2FF',
    border: '#E4E4E8',
    borderStrong: '#D2D2D8',
    text: '#18181B',
    muted: '#5F5F6B',
    faint: '#71717A',
    accent: '#3D63E0',
    accentText: '#FFFFFF',
    ok: '#16A34A',
    warn: '#B7791F',
    warnBg: '#FFF8EB',
    warnBorder: '#F1D49B',
    error: '#DC2626',
    errorBg: '#FEF2F2',
    errorBorder: '#F5C2C2',
  },
}

export const sansFont = '"Inter Variable", Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif'
export const monoFont = '"JetBrains Mono Variable", "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace'

declare module '@mui/material/styles' {
  interface Theme {
    tokens: Tokens
  }
  interface ThemeOptions {
    tokens?: Tokens
  }
}

export function buildTheme(mode: ColourMode): Theme {
  const t = tokens[mode]
  return createTheme({
    tokens: t,
    palette: {
      mode,
      primary: { main: t.accent, contrastText: t.accentText },
      secondary: { main: t.muted },
      success: { main: t.ok },
      warning: { main: t.warn },
      error: { main: t.error },
      background: { default: t.page, paper: t.panel },
      text: { primary: t.text, secondary: t.muted, disabled: t.faint },
      divider: t.border,
      action: { hover: t.hover, selected: t.selected },
    },
    shape: { borderRadius: 5 },
    typography: {
      fontFamily: sansFont,
      fontSize: 13,
      htmlFontSize: 16,
      h4: { fontSize: 15, fontWeight: 600, letterSpacing: '-0.01em', lineHeight: 1.4 },
      h5: { fontSize: 15, fontWeight: 600 },
      h6: { fontSize: 13.5, fontWeight: 600, lineHeight: 1.4 },
      subtitle1: { fontSize: 13, fontWeight: 600 },
      subtitle2: { fontSize: 12.5, fontWeight: 600 },
      body1: { fontSize: 13, lineHeight: 1.5 },
      body2: { fontSize: 12.5, lineHeight: 1.5 },
      caption: { fontSize: 11.5, lineHeight: 1.45, color: t.muted },
      overline: { fontSize: 11.5, fontWeight: 500, letterSpacing: 0, textTransform: 'none', color: t.muted },
      button: { textTransform: 'none', fontWeight: 500, fontSize: 12.5 },
    },
    components: {
      MuiCssBaseline: {
        styleOverrides: {
          body: { background: t.page, color: t.text, fontSize: 13 },
          '::selection': { background: alpha(t.accent, 0.35) },
          code: { fontFamily: monoFont, fontSize: '0.95em' },
        },
      },
      MuiButtonBase: { defaultProps: { disableRipple: true } },
      MuiButton: {
        defaultProps: { variant: 'outlined', color: 'inherit', disableElevation: true, size: 'small' },
        styleOverrides: {
          root: {
            minHeight: 30,
            padding: '0 11px',
            borderRadius: 5,
            whiteSpace: 'nowrap',
            '& .MuiButton-startIcon': { marginRight: 6, marginLeft: -2 },
            '& .MuiButton-startIcon > *:nth-of-type(1), & .MuiButton-endIcon > *:nth-of-type(1)': { fontSize: 16 },
            '&.MuiButton-outlined.MuiButton-colorError': { color: t.error, borderColor: alpha(t.error, 0.35) },
            '&.MuiButton-outlined.MuiButton-colorError:hover': { borderColor: t.error, background: t.errorBg },
          },
          sizeSmall: { minHeight: 26, padding: '0 9px', fontSize: 12 },
          outlined: {
            borderColor: t.border,
            background: t.panel,
            '&:hover': { borderColor: t.borderStrong, background: t.hover },
          },
          text: { '&:hover': { background: t.hover } },
          contained: {
            '&:hover': { background: alpha(t.accent, 0.88) },
          },
        },
      },
      MuiIconButton: {
        defaultProps: { size: 'small' },
        styleOverrides: {
          root: { borderRadius: 5, color: t.muted, '&:hover': { color: t.text, background: t.hover } },
          sizeSmall: { padding: 4, '& svg': { fontSize: 16 } },
        },
      },
      MuiPaper: {
        defaultProps: { elevation: 0 },
        styleOverrides: { root: { backgroundImage: 'none' }, outlined: { borderColor: t.border } },
      },
      MuiCard: {
        defaultProps: { variant: 'outlined' },
        styleOverrides: { root: { borderRadius: 8, background: t.panel } },
      },
      MuiCardContent: {
        styleOverrides: { root: { padding: 16, '&:last-child': { paddingBottom: 16 } } },
      },
      MuiCardHeader: {
        styleOverrides: {
          root: { padding: '12px 16px', borderBottom: `1px solid ${t.border}` },
          title: { fontSize: 13, fontWeight: 600 },
          subheader: { fontSize: 12, color: t.muted },
        },
      },
      MuiTableContainer: {
        styleOverrides: { root: { borderRadius: 8 } },
      },
      MuiTable: { defaultProps: { size: 'small' } },
      MuiTableCell: {
        styleOverrides: {
          root: { borderBottom: `1px solid ${t.border}`, padding: '0 12px', height: 40, fontSize: 12.5 },
          body: { '.MuiTable-root.dense &': { whiteSpace: 'nowrap' } },
          head: { height: 34, color: t.muted, fontWeight: 500, fontSize: 12, background: 'transparent', whiteSpace: 'nowrap' },
          sizeSmall: { padding: '0 12px' },
        },
      },
      MuiTableRow: {
        styleOverrides: {
          root: {
            '&.MuiTableRow-hover:hover': { background: t.hover },
            '&.Mui-selected, &.Mui-selected:hover': { background: t.selected, boxShadow: `inset 2px 0 0 ${t.accent}` },
            '&:last-child td': { borderBottom: 0 },
          },
        },
      },
      MuiChip: {
        defaultProps: { size: 'small' },
        styleOverrides: {
          root: {
            borderRadius: 4,
            height: 20,
            fontSize: 11.5,
            fontWeight: 500,
            border: `1px solid ${t.border}`,
            '&.MuiChip-filled.MuiChip-colorDefault': { background: t.hover, color: t.text },
            '&.MuiChip-colorSuccess': { background: alpha(t.ok, 0.12), color: t.ok, borderColor: alpha(t.ok, 0.28) },
            '&.MuiChip-colorWarning': { background: t.warnBg, color: t.warn, borderColor: t.warnBorder },
            '&.MuiChip-colorError': { background: t.errorBg, color: t.error, borderColor: t.errorBorder },
            '&.MuiChip-colorPrimary': { background: alpha(t.accent, 0.14), color: t.accent, borderColor: alpha(t.accent, 0.3) },
            '& .MuiChip-icon': { color: 'inherit', fontSize: 13, marginLeft: 5, marginRight: -3 },
            '&.MuiChip-clickable:hover': { filter: 'brightness(1.15)' },
          },
          label: { padding: '0 7px' },
          outlined: { borderColor: t.border },
        },
      },
      MuiAlert: {
        defaultProps: { variant: 'outlined' },
        styleOverrides: {
          root: {
            borderRadius: 6,
            padding: '4px 12px',
            fontSize: 12.5,
            alignItems: 'center',
            color: t.text,
            '&.MuiAlert-colorError': { background: t.errorBg, borderColor: t.errorBorder, '& .MuiAlert-icon': { color: t.error } },
            '&.MuiAlert-colorWarning': { background: t.warnBg, borderColor: t.warnBorder, '& .MuiAlert-icon': { color: t.warn } },
            '&.MuiAlert-colorInfo': { background: t.raised, borderColor: t.border, '& .MuiAlert-icon': { color: t.accent } },
            '&.MuiAlert-colorSuccess': { background: alpha(t.ok, 0.06), borderColor: alpha(t.ok, 0.3), '& .MuiAlert-icon': { color: t.ok } },
          },
          icon: { padding: 0, marginRight: 10, '& svg': { fontSize: 17 } },
          message: { padding: '6px 0' },
          action: { paddingTop: 0, marginRight: -4 },
        },
      },
      MuiAlertTitle: {
        styleOverrides: { root: { fontSize: 12.5, fontWeight: 600, marginBottom: 2, marginTop: 0 } },
      },
      MuiTextField: { defaultProps: { size: 'small' } },
      MuiFormControl: { defaultProps: { size: 'small' } },
      MuiInputLabel: {
        styleOverrides: { root: { fontSize: 12.5, color: t.muted } },
      },
      MuiOutlinedInput: {
        styleOverrides: {
          root: {
            fontSize: 12.5,
            borderRadius: 5,
            background: t.raised,
            '& .MuiOutlinedInput-notchedOutline': { borderColor: t.border },
            '&:hover .MuiOutlinedInput-notchedOutline': { borderColor: t.borderStrong },
            '&.Mui-focused .MuiOutlinedInput-notchedOutline': { borderColor: t.accent, borderWidth: 1 },
          },
          input: { padding: '7px 10px' },
          multiline: { padding: '8px 10px' },
        },
      },
      MuiSelect: { styleOverrides: { select: { minHeight: 0 } } },
      MuiFormHelperText: { styleOverrides: { root: { fontSize: 11.5, marginLeft: 0, marginTop: 4 } } },
      MuiFormControlLabel: { styleOverrides: { label: { fontSize: 12.5 } } },
      MuiCheckbox: { defaultProps: { size: 'small' }, styleOverrides: { root: { padding: 5 } } },
      MuiRadio: { defaultProps: { size: 'small' }, styleOverrides: { root: { padding: 5 } } },
      MuiSwitch: { defaultProps: { size: 'small' } },
      MuiMenu: {
        styleOverrides: { paper: { border: `1px solid ${t.border}`, background: t.raised, marginTop: 4 } },
      },
      MuiMenuItem: {
        styleOverrides: { root: { fontSize: 12.5, minHeight: 30, '&.Mui-selected': { background: t.selected } } },
      },
      MuiDialog: {
        styleOverrides: { paper: { border: `1px solid ${t.border}`, borderRadius: 10, background: t.panel } },
      },
      MuiDialogTitle: {
        styleOverrides: { root: { fontSize: 14, fontWeight: 600, padding: '14px 18px', borderBottom: `1px solid ${t.border}` } },
      },
      MuiDialogContent: { styleOverrides: { root: { padding: '16px 18px' } } },
      MuiDialogActions: { styleOverrides: { root: { padding: '10px 18px', borderTop: `1px solid ${t.border}` } } },
      MuiTabs: {
        styleOverrides: {
          root: { minHeight: 38, borderBottom: `1px solid ${t.border}` },
          indicator: { height: 2, background: t.accent },
        },
      },
      MuiTab: {
        styleOverrides: {
          root: { minHeight: 38, minWidth: 0, padding: '0 2px', marginRight: 20, fontSize: 12.5, fontWeight: 500, color: t.muted, '&.Mui-selected': { color: t.text } },
        },
      },
      MuiToggleButton: {
        styleOverrides: {
          root: { height: 28, padding: '0 10px', fontSize: 12, textTransform: 'none', color: t.muted, borderColor: t.border, '&.Mui-selected': { background: t.selected, color: t.text } },
        },
      },
      MuiTooltip: {
        styleOverrides: { tooltip: { fontSize: 11.5, background: t.raised,color: t.text, border: `1px solid ${t.border}` } },
      },
      MuiLinearProgress: {
        styleOverrides: { root: { height: 3, borderRadius: 2, background: t.border } },
      },
      MuiDivider: { styleOverrides: { root: { borderColor: t.border } } },
      MuiAccordion: {
        styleOverrides: { root: { background: t.panel, border: `1px solid ${t.border}`, '&:before': { display: 'none' } } },
      },
    },
  })
}
