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
import { GripVertical } from 'lucide-react'
import { useRef, type PointerEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

export function ModelDragHandle(props: {
  label: string
  previous: number
  next: number
  disabled: boolean
  onHover: (to: number | undefined) => void
  onMove: (to: number) => void
}) {
  const { t } = useTranslation()
  const pointer = useRef<number | null>(null)
  const hint = t(
    'Drag to change priority. Use arrow keys to move, Escape to cancel.'
  )
  function target(e: PointerEvent<HTMLButtonElement>) {
    const row = document
      .elementFromPoint(e.clientX, e.clientY)
      ?.closest<HTMLElement>('[data-model-rank]')
    return row &&
      row.parentElement === e.currentTarget.closest('[data-rank-list]')
      ? Number(row.dataset.modelRank)
      : -1
  }
  return (
    <Button
      type='button'
      variant='ghost'
      size='icon-sm'
      className='cursor-grab touch-none active:cursor-grabbing'
      aria-label={`${hint} ${props.label}`}
      title={hint}
      disabled={props.disabled}
      onPointerDown={(e) => {
        if (!e.isPrimary || e.button !== 0) return
        pointer.current = e.pointerId
        e.currentTarget.focus()
        e.currentTarget.setPointerCapture(e.pointerId)
      }}
      onPointerMove={(e) => {
        if (e.currentTarget.hasPointerCapture(e.pointerId)) {
          props.onHover(target(e))
        }
      }}
      onPointerUp={(e) => {
        if (!e.currentTarget.hasPointerCapture(e.pointerId)) {
          return
        }
        const to = target(e)
        e.currentTarget.releasePointerCapture(e.pointerId)
        props.onHover(undefined)
        props.onMove(to)
      }}
      onLostPointerCapture={() => {
        pointer.current = null
        props.onHover(undefined)
      }}
      onKeyDown={(e) => {
        if (
          e.key === 'Escape' &&
          pointer.current !== null &&
          e.currentTarget.hasPointerCapture(pointer.current)
        ) {
          e.currentTarget.releasePointerCapture(pointer.current)
          props.onHover(undefined)
        }
        if (
          ['ArrowLeft', 'ArrowUp', 'ArrowRight', 'ArrowDown'].includes(e.key)
        ) {
          e.preventDefault()
          props.onMove(
            ['ArrowLeft', 'ArrowUp'].includes(e.key)
              ? props.previous
              : props.next
          )
        }
      }}
    >
      <GripVertical />
    </Button>
  )
}
