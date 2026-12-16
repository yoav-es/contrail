import {
  createSortedRowModel,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  sortFn_text,
  tableFeatures,
} from '@tanstack/react-table'

// TanStack Table v9 is modular: a table only gets the features registered
// here (just sorting) and the sort functions it names, which keeps the
// bundle small. Column helpers take `AppFeatures` so columns type-check.
export const tableFeatureSet = tableFeatures({
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  sortFns: { alphanumeric: sortFn_alphanumeric, text: sortFn_text, basic: sortFn_basic },
})

export type AppFeatures = typeof tableFeatureSet
