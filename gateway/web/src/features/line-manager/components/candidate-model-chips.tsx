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
import { Check, GripVertical, X } from 'lucide-react'
import { useRef, useState, type PointerEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { ButtonGroup } from '@/components/ui/button-group'
import { cn } from '@/lib/utils'

import type { RouteChannel } from '../types'

export function CandidateModelChips(props: {
  member: RouteChannel
  onChange: (member: RouteChannel) => void
  onRemove: (name: string) => void
}) {
  const { t } = useTranslation()
  const list = useRef<HTMLDivElement>(null)
  const activePointer = useRef<number | null>(null)
  const [over, setOver] = useState<string>()
  const { models } = props.member
  const hint = t(
    'Drag to change priority. Use arrow keys to move, Escape to cancel.'
  )

  function move(from: number, to: number) {
    if (to < 0 || to >= models.length || from === to) return
    const next = [...models]
    const [moved] = next.splice(from, 1)
    next.splice(to, 0, moved)
    props.onChange({ ...props.member, model_mode: 'priority', models: next })
  }
  function target(event: PointerEvent<HTMLButtonElement>) {
    const chip = document
      .elementFromPoint(event.clientX, event.clientY)
      ?.closest<HTMLElement>('[data-candidate-model]')
    return chip?.parentElement === list.current
      ? chip?.dataset.candidateModel
      : undefined
  }

  return (
    <div ref={list} className='flex flex-wrap gap-2'>
      {models.map((model, index) => (
        <ButtonGroup
          key={model.name}
          aria-label={model.name}
          data-candidate-model={model.name}
          className={cn(
            'max-w-full items-center rounded-lg border',
            model.enabled && 'bg-secondary',
            over === model.name && 'ring-primary ring-2'
          )}
        >
          <Button
            type='button'
            variant='ghost'
            size='icon-xs'
            disabled={models.length < 2}
            className='text-muted-foreground cursor-grab touch-none active:cursor-grabbing'
            aria-label={`${hint} ${model.name}`}
            title={hint}
            onPointerDown={(event) => {
              if (!event.isPrimary || event.button !== 0) return
              activePointer.current = event.pointerId
              event.currentTarget.focus()
              event.currentTarget.setPointerCapture(event.pointerId)
            }}
            onPointerMove={(event) => {
              if (event.currentTarget.hasPointerCapture(event.pointerId)) {
                setOver(target(event))
              }
            }}
            onPointerUp={(event) => {
              if (!event.currentTarget.hasPointerCapture(event.pointerId)) {
                return
              }
              const name = target(event)
              event.currentTarget.releasePointerCapture(event.pointerId)
              setOver(undefined)
              move(
                index,
                models.findIndex((m) => m.name === name)
              )
            }}
            onLostPointerCapture={() => {
              activePointer.current = null
              setOver(undefined)
            }}
            onKeyDown={(event) => {
              if (event.key === 'Escape') {
                // Release pointer capture without committing the drop.
                if (
                  activePointer.current !== null &&
                  event.currentTarget.hasPointerCapture(activePointer.current)
                ) {
                  event.currentTarget.releasePointerCapture(
                    activePointer.current
                  )
                  setOver(undefined)
                }
                return
              }
              if (
                !['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(
                  event.key
                )
              ) {
                return
              }
              event.preventDefault()
              move(
                index,
                index + (['ArrowLeft', 'ArrowUp'].includes(event.key) ? -1 : 1)
              )
            }}
          >
            <GripVertical aria-hidden />
          </Button>
          <Button
            type='button'
            size='sm'
            variant='ghost'
            className='h-auto min-h-8 min-w-0 shrink px-1 break-all whitespace-normal'
            aria-pressed={model.enabled}
            onClick={() =>
              props.onChange({
                ...props.member,
                models: models.map((m, i) =>
                  i === index ? { ...m, enabled: !m.enabled } : m
                ),
              })
            }
          >
            {model.enabled && <Check aria-hidden />}
            {model.name}
          </Button>
          <Button
            type='button'
            variant='ghost'
            size='icon-xs'
            className='text-muted-foreground hover:text-destructive'
            aria-label={`${t('Remove model')} ${model.name}`}
            title={t('Remove model')}
            onClick={() => props.onRemove(model.name)}
          >
            <X aria-hidden />
          </Button>
        </ButtonGroup>
      ))}
    </div>
  )
}
