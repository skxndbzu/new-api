import { useQueryClient } from '@tanstack/react-query'
import {
  Activity,
  FileSearch,
  Mail,
  RefreshCw,
  Settings2,
  ShieldBan,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { moderationKey, useModerationPermission } from './api'
import { ModerationOverview } from './overview'
import { ModerationRecords } from './records'
import { ModerationRestrictions } from './restrictions'
import { ModerationSettings } from './settings'
import { ModerationWarningEmails } from './warning-emails'

export function RequestModeration() {
  const { t } = useTranslation()
  const [tab, setTab] = useState('overview')
  const [recordFilters, setRecordFilters] =
    useState<Record<string, string | boolean>>()
  const [recordViewKey, setRecordViewKey] = useState(0)
  const client = useQueryClient()
  const canConfigure = useModerationPermission('write')
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Request moderation')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          size='sm'
          onClick={() =>
            void client.invalidateQueries({ queryKey: moderationKey })
          }
        >
          <RefreshCw className='size-4' />
          {t('Refresh')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-4'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Reviews run asynchronously. Restrictions apply only to future requests.'
            )}
          </p>
          <Tabs
            value={tab}
            onValueChange={(value) => setTab(String(value))}
            className='gap-5'
          >
            <TabsList
              variant='line'
              className='w-full justify-start overflow-x-auto overflow-y-hidden border-b [&_[data-slot=tabs-trigger]]:after:bottom-0'
            >
              <TabsTrigger value='overview'>
                <Activity className='size-4' />
                {t('Overview')}
              </TabsTrigger>
              <TabsTrigger value='records'>
                <FileSearch className='size-4' />
                {t('Moderation records')}
              </TabsTrigger>
              <TabsTrigger value='violations'>
                <ShieldBan className='size-4' />
                {t('Violating requests')}
              </TabsTrigger>
              <TabsTrigger value='warning-emails'>
                <Mail className='size-4' />
                {t('Warning emails')}
              </TabsTrigger>
              <TabsTrigger value='restrictions'>
                <ShieldBan className='size-4' />
                {t('Restrictions')}
              </TabsTrigger>
              {canConfigure && (
                <TabsTrigger value='settings'>
                  <Settings2 className='size-4' />
                  {t('Settings')}
                </TabsTrigger>
              )}
            </TabsList>
            <TabsContent value='overview'>
              {tab === 'overview' && (
                <ModerationOverview
                  onRecords={(filters) => {
                    setRecordFilters(filters)
                    setRecordViewKey((key) => key + 1)
                    setTab('records')
                  }}
                  onConfigure={
                    canConfigure ? () => setTab('settings') : undefined
                  }
                />
              )}
            </TabsContent>
            <TabsContent value='records'>
              {tab === 'records' && (
                <ModerationRecords
                  key={recordViewKey}
                  initialFilters={recordFilters}
                />
              )}
            </TabsContent>
            <TabsContent value='violations'>
              {tab === 'violations' && (
                <ModerationRecords initialView='violations' />
              )}
            </TabsContent>
            <TabsContent value='warning-emails'>
              {tab === 'warning-emails' && <ModerationWarningEmails />}
            </TabsContent>
            <TabsContent value='restrictions'>
              {tab === 'restrictions' && <ModerationRestrictions />}
            </TabsContent>
            {canConfigure && (
              <TabsContent value='settings'>
                {tab === 'settings' && <ModerationSettings />}
              </TabsContent>
            )}
          </Tabs>
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
