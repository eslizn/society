// Package cbsstore adapts github.com/eslizn/cbs (pure-Go Cloud Backed SQLite)
// to core/seam/storage.Store with zero global singletons, zero environment
// variable reads, and a strict 6-table compact schema (< 3000B Page-1 budget).
package cbsstore
