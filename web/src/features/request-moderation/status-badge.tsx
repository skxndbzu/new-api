import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'

import { statusLabel } from './status'

export function ModerationStatusBadge(props: {
  value: string
  label?: string
}) {
  const { t } = useTranslation()
  if (!props.value) return <span className='text-muted-foreground'>—</span>
  let variant: 'secondary' | 'warning' | 'destructive' | 'outline' = 'outline'
  if (['safe', 'completed', 'succeeded'].includes(props.value)) {
    variant = 'secondary'
  }
  if (
    [
      'suspicious',
      'upstream_blocked',
      'uncertain',
      'pending',
      'running',
      'retry',
      'budget_paused',
      'action_unknown',
    ].includes(props.value)
  ) {
    variant = 'warning'
  }
  if (['violation', 'failed'].includes(props.value)) variant = 'destructive'
  return (
    <Badge variant={variant}>
      {props.label ?? statusLabel(props.value, t)}
    </Badge>
  )
}
