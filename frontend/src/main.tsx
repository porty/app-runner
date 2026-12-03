import { StrictMode, useMemo, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { CssBaseline, ThemeProvider } from '@mui/material'
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'

import App from './App'
import './index.css'
import { buildTheme, type ColourMode } from './theme'
import {
  defaultRefreshSpeed,
  isRefreshSpeed,
  refreshSpeedStorageKey,
  type RefreshSpeed,
} from './refreshSettings'

function initialColourMode(): ColourMode {
  const savedMode = localStorage.getItem('app-runner-colour-mode')
  if (savedMode === 'light' || savedMode === 'dark') {
    return savedMode
  }
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

function initialRefreshSpeed(): RefreshSpeed {
  const savedSpeed = localStorage.getItem(refreshSpeedStorageKey)
  return isRefreshSpeed(savedSpeed) ? savedSpeed : defaultRefreshSpeed(window.location.hostname)
}

function Root() {
  const [mode, setMode] = useState<ColourMode>(initialColourMode)
  const [refreshSpeed, setRefreshSpeed] = useState<RefreshSpeed>(initialRefreshSpeed)
  const theme = useMemo(() => buildTheme(mode), [mode])

  const toggleMode = () => {
    setMode((currentMode) => {
      const nextMode = currentMode === 'dark' ? 'light' : 'dark'
      localStorage.setItem('app-runner-colour-mode', nextMode)
      return nextMode
    })
  }

  const changeRefreshSpeed = (speed: RefreshSpeed) => {
    localStorage.setItem(refreshSpeedStorageKey, speed)
    setRefreshSpeed(speed)
  }

  return (
    <ThemeProvider theme={theme}>
      <CssBaseline />
      <BrowserRouter>
        <App
          mode={mode}
          onToggleMode={toggleMode}
          refreshSpeed={refreshSpeed}
          onRefreshSpeedChange={changeRefreshSpeed}
        />
      </BrowserRouter>
    </ThemeProvider>
  )
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <Root />
  </StrictMode>,
)
