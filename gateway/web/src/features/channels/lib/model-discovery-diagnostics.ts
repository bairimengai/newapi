/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'

const categories = {
  configuration: [
    'Configuration incomplete',
    'Check the base URL, forwarding routes and model list route. Manual model entry remains available.',
  ],
  connection: [
    'Connection failed',
    'Check DNS, network access, proxy settings and the upstream service.',
  ],
  tls: [
    'TLS connection failed',
    'Check the certificate chain, server name and system time.',
  ],
  authentication: [
    'Authentication layer unconfirmed',
    'Check the administrator session and upstream credentials separately. This response alone does not prove that the upstream key is invalid.',
  ],
  path: [
    'Model list path unavailable',
    'Check the base URL prefix and model list path; a missing endpoint does not prove inference is unavailable.',
  ],
  unsupported: [
    'Model discovery unsupported',
    'Enter model names manually and verify inference separately.',
  ],
  format: [
    'Unexpected model list format',
    'Check whether this endpoint returns the model list format expected by the selected channel type.',
  ],
  unknown: [
    'Unclassified discovery failure',
    'Review the reported error and verify the management connection and upstream endpoint separately.',
  ],
} as const
export type DiscoveryDiagnostic = {
  category: keyof typeof categories
  source: string
  title: string
  help: string
}

export function classifyModelDiscoveryError(
  error: unknown
): DiscoveryDiagnostic {
  let category: keyof typeof categories = 'unknown'
  let origin = 'unconfirmed'
  const sources = getServerErrorSources(error)
  for (const source of sources) {
    const diagnostic = source.diagnostic
    if (
      diagnostic &&
      typeof diagnostic === 'object' &&
      'category' in diagnostic &&
      typeof diagnostic.category === 'string' &&
      Object.hasOwn(categories, diagnostic.category)
    ) {
      category = diagnostic.category as keyof typeof categories
      if ('source' in diagnostic && typeof diagnostic.source === 'string') {
        origin = diagnostic.source
      }
      return {
        category,
        source: origin,
        title:
          category === 'authentication' && origin === 'upstream'
            ? 'Upstream authentication rejected'
            : categories[category][0],
        help:
          category === 'authentication' && origin === 'upstream'
            ? 'The upstream rejected authentication or access. Check credentials, permissions and provider policy; this alone does not prove the key is invalid.'
            : categories[category][1],
      }
    }
  }
  const codes = sources
    .map((source) => source.code)
    .filter((value) => typeof value === 'string')
  if (
    codes.some((code) =>
      [
        'ECONNREFUSED',
        'ECONNRESET',
        'ENOTFOUND',
        'ETIMEDOUT',
        'ECONNABORTED',
        'ERR_NETWORK',
      ].includes(code)
    )
  ) {
    category = 'connection'
  } else if (
    codes.some((code) =>
      [
        'CERT_HAS_EXPIRED',
        'ERR_TLS_CERT_ALTNAME_INVALID',
        'UNABLE_TO_VERIFY_LEAF_SIGNATURE',
      ].includes(code)
    )
  ) {
    category = 'tls'
  } else if (sources.some((source) => source.name === 'SyntaxError')) {
    category = 'format'
  } else {
    const status = getServerErrorStatus(error)
    if (status === 401 || status === 403) category = 'authentication'
    if (status === 404) category = 'path'
    if (status === 405 || status === 501) category = 'unsupported'
  }
  return {
    category,
    source: origin,
    title: categories[category][0],
    help: categories[category][1],
  }
}
