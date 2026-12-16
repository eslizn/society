package migrations

import "go.laravel.com/db"

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_users_table", Run: createUsersTable},
	{Name: "0001_01_01_000001_create_cache_table", Run: createCacheTable},
	{Name: "0001_01_01_000002_create_jobs_table", Run: createJobsTable},
	{Name: "2026_12_11_120000_create_bots_table", Run: createBotsTable},
	{Name: "2026_12_11_120100_create_bot_members_table", Run: createBotMembersTable},
	{Name: "2026_12_11_120200_create_bot_modules_table", Run: createBotModulesTable},
	{Name: "2026_12_11_120300_create_telegram_updates_table", Run: createTelegramUpdatesTable},
	{Name: "2026_12_16_000000_add_bot_and_update_indexes", Run: addBotAndUpdateIndexes},
	{Name: "2026_12_16_120000_create_multi_account_platform_tables", Run: createMultiAccountPlatformTables},
	{Name: "2026_12_16_180000_add_locale_to_users_table", Run: addLocaleToUsersTable},
	{Name: "2026_12_17_000000_generalize_platform_tables", Run: generalizePlatformTables},
	{Name: "2026_12_18_000000_create_publishing_and_media_tables", Run: createPublishingAndMediaTables},
	{Name: "2026_12_19_000000_create_oauth_analytics_and_workflow_tables", Run: createOAuthAnalyticsAndWorkflowTables},
	{Name: "2026_12_20_000000_create_executor_nodes_and_remote_sessions", Run: createExecutorNodesAndRemoteSessions},
}
