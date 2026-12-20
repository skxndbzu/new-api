import type {
  ColumnDef,
  OnChangeFn,
  PaginationState,
} from '@tanstack/react-table'
import type { ReactNode } from 'react'

import {
  DataTableView,
  DataTablePagination,
  MobileCardList,
  useDataTable,
} from '@/components/data-table'
import { useIsMobile } from '@/hooks/use-mobile'

export function ModerationTable<T>(props: {
  items: T[]
  columns: ColumnDef<T, unknown>[]
  total: number
  pagination: PaginationState
  onPaginationChange: OnChangeFn<PaginationState>
  loading: boolean
  emptyState?: ReactNode
  mobileCards?: boolean
}) {
  const isMobile = useIsMobile()
  const { table } = useDataTable({
    data: props.items,
    columns: props.columns,
    totalCount: props.total,
    pagination: props.pagination,
    onPaginationChange: props.onPaginationChange,
    manualPagination: true,
    manualFiltering: true,
    enableSorting: false,
    enableRowSelection: false,
  })
  let content = (
    <DataTableView
      table={table}
      isLoading={props.loading}
      emptyContent={props.emptyState}
    />
  )
  if (props.mobileCards && isMobile) {
    content = <MobileCardList table={table} isLoading={props.loading} />
    if (!props.loading && props.items.length === 0 && props.emptyState) {
      content = <div className='rounded-lg border'>{props.emptyState}</div>
    }
  }
  return (
    <div className='space-y-3'>
      {content}
      <DataTablePagination table={table} />
    </div>
  )
}
