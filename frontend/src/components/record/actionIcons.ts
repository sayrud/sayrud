import { Archive, Check, CircleStop, Flag, Pause, Play, Rocket, RotateCw, ScanSearch, Send, X, Zap } from '@lucide/vue'
import type { Component } from 'vue'

/** The icons of the actions, an unknown one is shown as zap. */
export const ACTION_ICONS: Record<string, Component> = {
  zap: Zap,
  stop: CircleStop,
  retry: RotateCw,
  evaluate: ScanSearch,
  play: Play,
  pause: Pause,
  check: Check,
  close: X,
  flag: Flag,
  send: Send,
  rocket: Rocket,
  archive: Archive,
}

export const actionIcon = (name: string | undefined) => ACTION_ICONS[name ?? ''] ?? Zap
