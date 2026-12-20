// Cross-origin embeds need their own storage for login. Same-origin documents
// must not combine scripts and origin access, which would let them escape the sandbox.
export function getIframeSandbox(src: string, parentOrigin: string): string {
  const permissions =
    'allow-scripts allow-forms allow-popups allow-downloads allow-presentation'
  try {
    const target = new URL(src, parentOrigin)
    if (
      (target.protocol === 'https:' || target.protocol === 'http:') &&
      target.origin !== parentOrigin
    ) {
      return `${permissions} allow-same-origin`
    }
  } catch {
    // Invalid or opaque URLs retain the restrictive sandbox.
  }
  return permissions
}
