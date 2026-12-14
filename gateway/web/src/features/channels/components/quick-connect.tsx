import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { fetchTokenKey } from '@/features/keys/api'
import { api, getUserGroups } from '@/lib/api'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { fetchModels } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'

type Connection = {
  group: string
  model: string
  channel_id: number
  token_id: number
}

export function QuickConnect() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant='outline' onClick={() => setOpen(true)}>
        {t('Quick connect')}
      </Button>
      {open && <ConnectForm close={() => setOpen(false)} />}
    </>
  )
}

function ConnectForm(props: { close: () => void }) {
  const { t } = useTranslation()
  const cache = useQueryClient()
  const [url, setUrl] = useState('')
  const [key, setKey] = useState('')
  const [alias, setAlias] = useState('')
  const [names, setNames] = useState('')
  const [available, setAvailable] = useState<string[]>([])
  const [groupChoice, setGroupChoice] = useState('')
  const groups = useQuery({
    queryKey: ['quick-connect-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
  })
  const [price, setPrice] = useState('')
  const [needsPrice, setNeedsPrice] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<Connection>()
  const [token, setToken] = useState('')
  const [verified, setVerified] = useState(false)
  const [id] = useState(() => crypto.randomUUID())
  const baseUrl = url.trim().replace(/\/+$/, '').replace(/\/v1$/, '')
  const endpoint = `${window.location.origin}/v1`
  const selected = () => [
    ...new Set(
      names
        .split(/[\n,]/)
        .map((x) => x.trim())
        .filter(Boolean)
    ),
  ]

  async function discover() {
    const r = requireServerSuccess(
      await fetchModels({ type: 1, base_url: baseUrl, key: key.trim() })
    )
    const list = [...new Set(r.data || [])].filter(Boolean)
    if (!list.length) {
      throw new Error(t('Enter an upstream model name to continue.'))
    }
    setAvailable(list)
    if (!names.trim()) setNames(list[0])
    return list
  }
  async function connect() {
    let connection = result
    if (!connection) {
      let models = selected()
      if (!models.length) {
        try {
          models = [(await discover())[0]]
        } catch {
          throw new Error(
            t('Upstream discovery failed. Enter the model manually.')
          )
        }
      }
      const model = alias.trim() || models[0]
      const friendly =
        model
          .toLowerCase()
          .replaceAll(/[^a-z0-9_.-]+/g, '-')
          .replaceAll(/^-+|-+$/g, '')
          .slice(0, 34) || 'model'
      const group = groupChoice || `${friendly}-${id.slice(0, 8)}`
      const r = await api.post('/api/line-manager/quick-connect', {
        base_url: baseUrl,
        key: key.trim(),
        alias: model,
        models,
        group,
        join_existing: Boolean(groupChoice),
        request_id: id,
        price: needsPrice && price !== '' ? Number(price) : null,
      })
      connection = requireServerSuccess(r.data).data as Connection
      setResult(connection)
      setKey('')
      void cache.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
    }
    const secret = requireServerSuccess(
      await fetchTokenKey(connection.token_id)
    ).data?.key
    if (!secret) throw new Error(t('Could not retrieve the dedicated token.'))
    const bearer = secret.startsWith('sk-') ? secret : `sk-${secret}`
    setToken(bearer)
    const response = await fetch(`${endpoint}/chat/completions`, {
      method: 'POST',
      credentials: 'omit',
      redirect: 'error',
      signal: AbortSignal.timeout(90000),
      headers: {
        Authorization: `Bearer ${bearer}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: connection.model,
        messages: [{ role: 'user', content: 'Reply OK' }],
        stream: false,
      }),
    })
    const body = await response.json()
    if (
      !response.ok ||
      body.error ||
      !body.choices?.[0]?.message?.content?.trim?.()
    ) {
      throw new Error(
        String(
          body.error?.message || t('The model returned no chat response.')
        ).slice(0, 400)
      )
    }
    setVerified(true)
  }
  async function run(action: () => Promise<unknown>) {
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (e) {
      const message = getServerErrorMessage(e)
      if (message.includes('QUICK_CONNECT_PRICE_REQUIRED')) {
        setNeedsPrice(true)
        setError(
          t(
            'This model has no site price. Set the price for one call to continue.'
          )
        )
      } else setError(message)
    } finally {
      setBusy(false)
    }
  }
  let actionLabel = result ? t('Test connection') : t('Connect and test')
  if (busy) actionLabel = t('Working…')
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !busy) props.close()
      }}
      title={t('Quick connect')}
      description={t(
        'Choose a group for this upstream and test it with a model-limited token.'
      )}
      footer={
        <Button
          disabled={
            busy ||
            verified ||
            (!result &&
              (!url.trim() || !key.trim() || (needsPrice && price === '')))
          }
          onClick={() => void run(connect)}
        >
          {actionLabel}
        </Button>
      }
    >
      <div className='grid gap-3'>
        {!result && (
          <>
            <Label htmlFor='quick-group'>{t('Group')}</Label>
            <NativeSelect
              id='quick-group'
              value={groupChoice}
              disabled={busy}
              onChange={(e) => setGroupChoice(e.target.value)}
            >
              <NativeSelectOption value=''>
                {t('Create independent group')}
              </NativeSelectOption>
              <optgroup label={t('Join existing group')}>
                {Object.keys(groups.data?.data ?? {})
                  .filter((g) => g !== 'auto')
                  .map((g) => (
                    <NativeSelectOption key={g} value={g}>
                      {g}
                    </NativeSelectOption>
                  ))}
              </optgroup>
            </NativeSelect>
            {groups.isError && (
              <Button variant='outline' onClick={() => void groups.refetch()}>
                {t('Retry')}
              </Button>
            )}
            <Label htmlFor='quick-url'>{t('API Base URL')}</Label>
            <Input
              id='quick-url'
              value={url}
              onChange={(e) => {
                setUrl(e.target.value)
                setAvailable([])
              }}
              disabled={busy}
              placeholder='https://api.example.com/v1'
            />
            <Label htmlFor='quick-key'>{t('Upstream API key')}</Label>
            <Input
              id='quick-key'
              type='password'
              autoComplete='off'
              value={key}
              onChange={(e) => {
                setKey(e.target.value)
                setAvailable([])
              }}
              disabled={busy}
            />
            <details>
              <summary className='cursor-pointer'>
                {t('Model selection and alias')}
              </summary>
              <div className='grid gap-2 pt-2'>
                <Button
                  variant='outline'
                  disabled={busy || !url || !key}
                  onClick={() => void run(discover)}
                >
                  {t('Fetch models')}
                </Button>
                {available.length > 0 && (
                  <div className='flex max-h-28 flex-wrap gap-1 overflow-auto'>
                    {available.map((n) => (
                      <Button
                        key={n}
                        size='sm'
                        variant='outline'
                        disabled={busy || selected().includes(n)}
                        onClick={() => setNames([...selected(), n].join('\n'))}
                      >
                        {n}
                      </Button>
                    ))}
                  </div>
                )}
                <Label htmlFor='quick-models'>
                  {t('Upstream models in priority order, one per line')}
                </Label>
                <Textarea
                  id='quick-models'
                  value={names}
                  disabled={busy}
                  onChange={(e) => setNames(e.target.value)}
                />
                <Label htmlFor='quick-alias'>
                  {t('Public model alias (optional)')}
                </Label>
                <Input
                  id='quick-alias'
                  value={alias}
                  disabled={busy}
                  onChange={(e) => setAlias(e.target.value)}
                />
              </div>
            </details>
            {needsPrice && (
              <>
                <Label htmlFor='quick-price'>
                  {t('Price per request (USD)')}
                </Label>
                <Input
                  id='quick-price'
                  type='number'
                  min='0'
                  step='any'
                  disabled={busy}
                  value={price}
                  onChange={(e) => setPrice(e.target.value)}
                />
              </>
            )}
          </>
        )}
        {result && (
          <>
            <p>
              {verified
                ? t('Verified using the dedicated token')
                : t(
                    'Configuration saved. Testing is available without creating another channel.'
                  )}
            </p>
            <p>
              {t('Channel')} #{result.channel_id} · {t('Group')} {result.group}
            </p>
            <p>
              {endpoint} <CopyButton value={endpoint} />
            </p>
            <p>
              {result.model} <CopyButton value={result.model} />
            </p>
            {token && (
              <>
                <CopyButton value={token} size='sm'>
                  {t('Copy dedicated token')}
                </CopyButton>
                <CopyButton
                  size='sm'
                  value={`curl ${endpoint}/chat/completions -H "Authorization: Bearer $NEW_API_KEY" -H "Content-Type: application/json" -d '${JSON.stringify({ model: result.model, messages: [{ role: 'user', content: 'Hello' }] }).replaceAll("'", "'\\''")}'`}
                >
                  {t('Copy request example')}
                </CopyButton>
              </>
            )}
          </>
        )}
        {error && (
          <p role='alert' className='text-destructive break-words'>
            {error}
          </p>
        )}
      </div>
    </Dialog>
  )
}
