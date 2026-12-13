package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/manishiitg/coding-agent-loop/workspace/cpuprofile"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/coding-agent-loop/workspace/handlers"
	"github.com/manishiitg/coding-agent-loop/workspace/security"
	"github.com/manishiitg/coding-agent-loop/workspace/slots"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/workspace/workspaceref"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// serverCmd represents the server command
var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Start the Planner REST API server",
	Long: `Start the HTTP server for the Planner REST API.

The server provides endpoints for:
- Document management (CRUD operations)
- Markdown structure analysis
- Search and navigation`,
	Run: runServer,
}

func init() {
	serverCmd.Flags().Bool("debug", false, "Enable debug mode")
	serverCmd.Flags().String("restore-crew-agentworks", "", "Put a stopped instance's Crew files back from a .agentworks move journal and exit")
	viper.BindPFlag("debug", serverCmd.Flags().Lookup("debug"))
}

func runServer(cmd *cobra.Command, args []string) {
	// With per-user accounts, what this service creates must be writable by the user's slot group
	// (the slot's own files are group-writable for the service in return) and closed to everyone else.
	slots.ApplyServiceUmask()
	cpuprofile.Start("workspace")
	// The workspace service never reads AUTH_SECRET; drop it from the
	// environment first so agent shells and other children cannot inherit it.
	os.Unsetenv("AUTH_SECRET")

	// Get configuration
	port := viper.GetString("port")
	docsDir := viper.GetString("docs-dir")
	debug := viper.GetBool("debug")

	absDocsDir, err := filepath.Abs(docsDir)
	if err != nil {
		fmt.Printf("Failed to resolve docs directory: %v\n", err)
		os.Exit(1)
	}
	docsDir = absDocsDir
	viper.Set("docs-dir", docsDir)

	// Create docs directory if it doesn't exist
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		fmt.Printf("Failed to create docs directory: %v\n", err)
		os.Exit(1)
	}

	if journal, _ := cmd.Flags().GetString("restore-crew-agentworks"); journal != "" {
		if err := crewroot.RestoreAgentworksMove(journal); err != nil {
			fmt.Printf("[CREW_AGENTWORKS_MIGRATION] restore failed: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// One place for a Crew's files (PLAT-746-924): moved once, before any traffic.
	// A failed move stops the workspace (servers and laptops alike) and says what
	// failed and how to put the files back.
	if count, journal, err := crewroot.MigrateToAgentworks(docsDir); err != nil {
		fmt.Printf("[CREW_AGENTWORKS_MIGRATION] Moving Crew files into each Crew's .agentworks folder failed, so the workspace did not start: %v\n", err)
		if journal != "" {
			fmt.Printf("[CREW_AGENTWORKS_MIGRATION] %d moves were done before it failed and are listed in %s. Fix the cause and start again to finish the move, or put those files back by running the workspace once with --restore-crew-agentworks %s\n", count, journal, journal)
		} else {
			fmt.Printf("[CREW_AGENTWORKS_MIGRATION] No files were moved. Fix the cause and start again.\n")
		}
		os.Exit(1)
	}
	// Platform scripts leave code/ for .agentworks/ (#4009): moved once, before any traffic, with a backup first.
	if _, _, backup, err := crewroot.MigratePlatformScripts(docsDir); err != nil {
		fmt.Printf("[PLATFORM_SCRIPTS_MIGRATION] Moving dashboard, Watcher and motion scripts out of code/ failed, so the workspace did not start: %v. Everything moved so far was copied first to %s. Fix the cause and start again to finish the move.\n", err, backup)
		os.Exit(1)
	}
	if _, _, backup, err := crewroot.MigrateExecutablePlatformScripts(docsDir); err != nil {
		fmt.Printf("[PLATFORM_SCRIPTS_MIGRATION] Moving project workflows' dashboard, Watcher and motion scripts out of code/ failed, so the workspace did not start: %v. Everything moved so far was copied first to %s. Fix the cause and start again to finish the move.\n", err, backup)
		os.Exit(1)
	}

	// Create default workspace subdirectories.
	// Root-level Chats/ and Downloads/ are kept for backwards compatibility with existing workspaces.
	// New sessions write to _users/<userID>/Chats/ instead (per-user isolation).
	defaultFolders := []string{"Chats", "Downloads", "Workflow",
		workspaceref.PhysicalPath("default", "Chats"), workspaceref.PhysicalPath("default", "memories"), workspaceref.PhysicalPath("default", "chat_history")}
	for _, folder := range defaultFolders {
		path := filepath.Join(docsDir, folder)
		if err := os.MkdirAll(path, 0755); err != nil {
			fmt.Printf("Warning: Failed to create folder %s: %v\n", folder, err)
		}
	}

	// Skills are installed in their owning workspace, never a shared library.
	handlers.StartWorkflowProcessSweeper(docsDir)

	// Set Gin mode
	if debug {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}

	// Create Gin router
	r := gin.Default()

	// Gzip compression
	r.Use(gzip.Gzip(gzip.DefaultCompression))

	// Add CORS middleware
	r.Use(func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, PATCH, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization, X-User-ID, X-Workspace-Token")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	})

	// Health check endpoint
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":        "healthy",
			"service":       "planner-api",
			"docs_dir":      docsDir,
			"shell_sandbox": security.CurrentSandboxCapability(),
		})
	})
	r.HEAD("/health", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	registerAPIRoutes(r)

	// Start server
	// Use net.Listen to support dynamic port allocation (port 0).
	// Native mode binds 127.0.0.1 as defense in depth. Process-execution routes
	// additionally require WORKSPACE_API_TOKEN when the managed AgentWorks
	// launcher configures it. Docker keeps the all-interfaces default so the
	// agent container can reach it over the compose network.
	host := viper.GetString("host")
	listener, err := net.Listen("tcp", host+":"+port)
	if err != nil {
		fmt.Printf("Failed to listen on %s:%s: %v\n", host, port, err)
		os.Exit(1)
	}

	// Get the actual port (in case 0 was used)
	actualPort := listener.Addr().(*net.TCPAddr).Port
	fmt.Printf("Starting Planner API server on port %d\n", actualPort)

	// Print a specific marker for Electron to parse
	fmt.Printf("DynamicPort: %d\n", actualPort)

	fmt.Printf("Docs directory: %s\n", docsDir)
	fmt.Printf("Health check: http://localhost:%d/health\n", actualPort)
	fmt.Printf("API docs: http://localhost:%d/api/documents\n", actualPort)

	if err := r.RunListener(listener); err != nil {
		fmt.Printf("Failed to start server: %v\n", err)
		os.Exit(1)
	}
}

// registerAPIRoutes mounts every /api route behind the workspace token.
func registerAPIRoutes(r *gin.Engine) {
	// API routes. With WORKSPACE_API_TOKEN configured every route requires it:
	// the service trusts X-User-ID, so only the agent server (which verifies
	// the caller and stamps that header) may reach it. Coding-CLI shells never
	// receive the token. Empty-token mode stays for standalone use.
	api := r.Group("/api", requireWorkspaceAPIToken())
	{
		// Search routes (separate paths to avoid conflicts)
		api.GET("/search", handlers.SearchDocuments)

		// File upload route
		api.POST("/upload", handlers.UploadFile)
		api.GET("/chat-attachments/*filepath", handlers.GetChatAttachment)

		// Shell execution route
		api.POST("/execute", requireWorkspaceAPIToken(), handlers.ExecuteShellCommand)
		// Sandboxed interactive shells (Code's plain shell); agent server only.
		api.POST("/shell/interactive/start", requireWorkspaceAPIToken(), handlers.StartInteractiveShell)
		api.POST("/shell/interactive/stop", requireWorkspaceAPIToken(), handlers.StopInteractiveShell)
		api.POST("/shell/interactive/resize", requireWorkspaceAPIToken(), handlers.ResizeInteractiveShell)
		api.POST("/shell/interactive/sweep", requireWorkspaceAPIToken(), handlers.SweepInteractiveShells)
		api.GET("/shell/interactive/attach", requireWorkspaceAPIToken(), handlers.AttachInteractiveShell)

		// SQLite query routes (report widgets + DatabasePopup). The query
		// connection is WAL-capable but query-only and statement-validated.
		api.POST("/dashboards", requireWorkspaceAPIToken(), handlers.DashboardOperation)
		api.POST("/query", handlers.QueryWorkflowDB)
		api.GET("/db/tables", handlers.GetWorkflowDBTables)
		// Mutations are internal agent/backend operations and require the workspace
		// service token that is deliberately absent from coding-CLI shells.
		api.POST("/mutate", requireWorkspaceAPIToken(), handlers.MutateWorkflowDB)
		// Report field updates are the narrow, structured write behind an HTML
		// report's window.report.updateField(...) — same auth tier as /api/query
		// (a normal browser session, not the workspace service token), but the
		// handler itself validates table/column against the live schema and never
		// accepts caller-supplied SQL, so it stays safe to expose to report JS.
		api.POST("/report-field", handlers.UpdateReportField)
		api.POST("/db/initialize", requireWorkspaceAPIToken(), handlers.InitializeWorkflowDB)
		api.POST("/db/backup-snapshot", requireWorkspaceAPIToken(), handlers.CreateWorkflowDatabaseBackupSnapshot)

		// CDP connectivity check (used by frontend to verify Chrome is reachable from container)
		api.GET("/cdp-check", handlers.CheckCdpConnection)

		// Live browser viewer and recording
		api.GET("/browser/live/:session/stream", requireWorkspaceAPIToken(), handlers.BrowserLiveStream)
		api.POST("/browser/live/:session/recording", requireWorkspaceAPIToken(), handlers.BrowserRecording)
		api.POST("/browser/live/:session/text", requireWorkspaceAPIToken(), handlers.BrowserViewerText)
		api.POST("/browser/live/:session/context", requireWorkspaceAPIToken(), handlers.BrowserChatContext)
		api.POST("/browser/live/:session/restore-tabs", requireWorkspaceAPIToken(), handlers.BrowserRestoreTabs)

		// Skills CLI routes (npx skills — runs inside container)
		api.POST("/skills/cli/install", requireWorkspaceAPIToken(), handleSkillInstall)
		api.POST("/skills/project/delete", requireWorkspaceAPIToken(), handleProjectSkillDelete)
		api.POST("/skills/workspace/plugins", requireWorkspaceAPIToken(), handlePluginPackages)
		api.POST("/skills/workspace/list", requireWorkspaceAPIToken(), handleWorkspaceSkillList)
		api.POST("/skills/workspace/delete", requireWorkspaceAPIToken(), handleWorkspaceSkillDelete)
		api.POST("/skills/workspace/import", requireWorkspaceAPIToken(), handleWorkspaceSkillImport)
		api.POST("/skills/workspace/files", requireWorkspaceAPIToken(), handleWorkspaceSkillFiles)
		api.POST("/skills/workspace/source", requireWorkspaceAPIToken(), handleWorkspaceSkillSource)
		// Append-only Code admin audit log (agent server only; the proxy refuses it).
		api.POST("/audit/crew-admin/append", handlers.AppendCodeAdminAudit)
		api.GET("/skills/cli/search", handleSkillSearch)
		api.GET("/skills/cli/available", handleSkillCLIAvailable)

		// Version management routes (separate from wildcard routes)
		api.GET("/versions/*filepath", handlers.GetFileVersionHistory)
		api.POST("/restore/*filepath", handlers.RestoreFileVersion)

		// Folder operations
		api.POST("/folders", handlers.CreateFolder)
		api.POST("/folders/copy", handlers.CopyFolder)
		api.DELETE("/folders/*folderpath", handlers.DeleteFolder)

		// Document management routes - SPECIFIC routes BEFORE wildcard
		api.OPTIONS("/documents", func(c *gin.Context) {
			c.Status(http.StatusNoContent)
		})
		api.POST("/shared-assets", requireConfiguredWorkspaceAPIToken(), handlers.SharedAssets)
		api.POST("/shared-file-write", requireConfiguredWorkspaceAPIToken(), handlers.SharedFileWrite)
		api.POST("/shared-file-upload", requireConfiguredWorkspaceAPIToken(), handlers.SharedFileUpload)
		api.POST("/shared-file-lifecycle", requireConfiguredWorkspaceAPIToken(), handlers.SharedFileLifecycle)
		api.POST("/documents", handlers.CreateDocument)
		api.GET("/documents", handlers.ListDocuments)

		// Glob search route (separate path to avoid wildcard conflict)
		api.GET("/glob", handlers.GlobDocuments)

		// Document operations with filepath (catch-all route - MUST BE LAST)
		api.Any("/documents/*filepath", handlers.HandleDocumentRequest)
	}
}
