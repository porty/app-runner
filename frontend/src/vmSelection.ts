// selectedVM returns the guest the inspector acts on: the explicitly selected
// one, and only while it is shown in the table. It never falls back to
// another guest, so a background refresh or a filter change cannot move the
// inspector's power controls onto a VM the user did not choose.
export function selectedVM<T extends { id: string }>(visible: readonly T[], selectedID: string): T | undefined {
  if (!selectedID) return undefined
  return visible.find((vm) => vm.id === selectedID)
}

// initialSelection picks the first visible guest when nothing has been
// selected yet, and otherwise keeps the current selection, even if that
// guest is hidden or gone.
export function initialSelection(visible: readonly { id: string }[], selectedID: string): string {
  return selectedID || (visible[0]?.id ?? '')
}
