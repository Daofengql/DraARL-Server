export function launchAppScheme(uri: string): void {
  if (!uri.startsWith('draarl://')) {
    return
  }
  window.location.assign(uri)
}
