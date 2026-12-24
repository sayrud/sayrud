package route

import (
	"net/http"
	"strings"

	"github.com/MEDIGO/go-healthz"
	"github.com/flamego/binding"
	"github.com/flamego/flamego"
	httpSwagger "github.com/swaggo/http-swagger/v2"
	"gorm.io/gorm"

	_ "github.com/wuhan005/sayrud/docs"
	"github.com/wuhan005/sayrud/frontend"
	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/conf"
	appcontext "github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/middleware"
	"github.com/wuhan005/sayrud/internal/observability/tracing"
	"github.com/wuhan005/sayrud/internal/route/api"
	"github.com/wuhan005/sayrud/internal/shortcut"
	"github.com/wuhan005/sayrud/internal/webhook"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// Options contains the dependencies used by the application router.
type Options struct {
	// Runtime owns shared collaboration and worker lifecycle in production.
	Runtime *Runtime
	// DB is the database connection.
	DB *gorm.DB
	// MetricsHandler serves /-/metrics, the route is not registered if it is nil.
	MetricsHandler http.Handler
}

// New creates the router of the application.
// @Title Sayrud API
// @Version 1.0
// @BasePath /_
// @Security BearerAuth
// @SecurityDefinitions.apikey BearerAuth
// @In header
// @Name Authorization
// @Description A personal access token as `Bearer sat_...`, created in the account settings or for a bot in the admin console. The web app signs in with the session cookie instead.
// @Description Tokens act as their user within the granted scopes: GET and HEAD need `read`, the other methods need `write`, except the read-only POST of querying and fetching records and resolving field options. The event stream needs `events` only.
// @Description The MCP server at `/_/mcp` accepts tokens only, and offers the tools of their scopes: `read` and `write` like the REST API, and `events` for the event stream. See docs/mcp.md.
// @Description Tokens can not call the admin console, the account, session, sign-in method, token and inbox routes, or the WebSockets.
// @Description They can not delete a project or transfer its ownership, create or delete the API keys of a workflow, create, test, update or delete a credential, or manage the webhooks either.
// @Description The record and comment creation, the record update and the record requests accept an `Idempotency-Key` header: the retries with the same key of the same user within 24 hours get the first response with `Idempotent-Replayed: true` instead of writing again.
func New(opts Options) *flamego.Flame {
	f := flamego.Classic()
	frontendHandler := frontend.Handler()

	f.Use(
		tracing.Middleware("sayrud"),
		staticAssets(frontendHandler),
		i18n.Middleware(),
		appcontext.Contexter(opts.DB),
	)
	hub := collab.NewHub(opts.DB)
	engine := shortcut.NewEngine(opts.DB, hub, conf.Shortcut.Workers)
	workflowEngine := workflow.NewEngine(opts.DB, hub, nil, conf.Shortcut.Workers)
	hub.SetWorkflowHooks(workflowEngine)
	// Without the runtime the dispatcher only sends the retries and the tests of the webhooks.
	dispatcher := webhook.NewDispatcher(opts.DB, hub, 1)
	if opts.Runtime != nil {
		hub, engine, workflowEngine, dispatcher = opts.Runtime.Hub, opts.Runtime.Engine, opts.Runtime.Workflow, opts.Runtime.Webhooks
	}
	f.Map(hub, engine, workflowEngine, dispatcher)

	canEdit := api.Project.RequireRole(db.ProjectRoleEditor)
	canManage := api.Project.RequireRole(db.ProjectRoleManager)
	isOwner := api.Project.RequireRole(db.ProjectRoleOwner)

	f.Group("/_", func() {
		f.Get("/site", api.Site.Get)
		f.Get("/setup/status", api.Setup.Installed)
		f.Get("/avatars/{fileUID}", api.Auth.Avatar)

		f.Get("/shares/resolve", api.Share.Resolve)
		f.Group("/shares/{shareToken}", func() {
			f.Post("/unlock", api.Share.LimitBody, form.Bind(form.UnlockLinkShare{}), api.Share.Unlock)
			f.Group("", func() {
				f.Get("", api.Share.Open)
				f.Get("/ws", api.Auth.SessionOnly, api.Share.Serve)
				f.Group("/tables/{tableUID}", func() {
					f.Get("/snapshot", api.Share.Snapshot)
					f.Get("/changesets", api.Share.Changesets)
					f.Get("/fields", api.Share.Fields)
					f.Get("/views", api.Share.Views)
					f.Post("/records/fetch", api.Collab.LimitFetchBody, form.Bind(form.FetchRecords{}), api.Share.FetchRecords)
					f.Post("/members/resolve", api.Collab.LimitFetchBody, form.Bind(form.ResolveMembers{}), api.Share.ResolveMembers)
					f.Get("/attachments/{fileUID}", api.Share.Attachment)
				}, api.Share.Tabler)
			}, api.Share.RequirePassword)
		}, api.Share.Loader)

		f.Group("/auth", func() {
			f.Post("/sign-up", form.Bind(form.SignUp{}), api.Auth.SignUp)
			f.Post("/sign-in", form.Bind(form.SignIn{}), api.Auth.SignIn)
			f.Post("/sign-out", api.Auth.SignOut)

			f.Combo("/profile").
				Get(api.Auth.TokenAuthenticator, api.Auth.Profile).
				Put(api.Auth.Authenticator, form.Bind(form.UpdateProfile{}), api.Auth.UpdateProfile)
			f.Put("/password", api.Auth.Authenticator, form.Bind(form.UpdatePassword{}), api.Auth.UpdatePassword)
			f.Combo("/avatar", api.Auth.Authenticator).
				Post(
					api.Auth.LimitAvatarUpload,
					binding.MultipartForm(form.UploadAvatar{}, binding.Options{MaxMemory: api.AvatarMaxSize}),
					api.Auth.UploadAvatar,
				).
				Delete(api.Auth.RemoveAvatar)
			f.Group("/sessions", func() {
				f.Combo("").
					Get(api.Account.ListSessions).
					Delete(api.Account.RevokeOtherSessions)
				f.Delete("/{sessionID}", api.Account.RevokeSession)
			}, api.Auth.Authenticator)
			f.Combo("/settings", api.Auth.Authenticator).
				Get(api.Account.GetSettings).
				Put(form.Bind(form.UpdateUserSettings{}), api.Account.UpdateSettings)
			f.Delete("/account", api.Auth.Authenticator, form.Bind(form.DeleteAccount{}), api.Account.DeleteAccount)
			f.Group("/tokens", func() {
				f.Combo("").
					Get(api.Account.ListTokens).
					Post(form.Bind(form.CreateAccessToken{}), api.Account.CreateToken)
				f.Delete("/{tokenID}", api.Account.RevokeToken)
			}, api.Auth.Authenticator)
			f.Group("/bots", func() {
				f.Combo("").
					Get(api.Account.ListBots).
					Post(form.Bind(form.CreateBot{}), api.Account.CreateBot)
				f.Group("/{userID}", func() {
					f.Combo("").
						Get(api.Account.GetBot).
						Put(form.Bind(form.UpdateBot{}), api.Account.UpdateBot).
						Delete(api.Account.DeleteBot)
					f.Put("/status", form.Bind(form.SetBotStatus{}), api.Account.SetBotStatus)
					f.Combo("/avatar").
						Post(
							api.Auth.LimitAvatarUpload,
							binding.MultipartForm(form.UploadAvatar{}, binding.Options{MaxMemory: api.AvatarMaxSize}),
							api.Account.UploadBotAvatar,
						).
						Delete(api.Account.RemoveBotAvatar)
					f.Put("/access", form.Bind(form.UpdateBotAccess{}), api.Account.UpdateBotAccess)
					f.Post("/token", api.Account.ResetBotToken)
				}, api.Account.OwnBotTargeter)
			}, api.Auth.Authenticator)

			f.Group("/sso/{slug}", func() {
				f.Get("/start", api.SSO.Start)
				f.Get("/callback", api.SSO.Callback)
				f.Post("/acs", api.SSO.ACS)
				f.Get("/metadata", api.SSO.Metadata)
			})
			f.Post("/ldap/{slug}/sign-in", form.Bind(form.LDAPSignIn{}), api.SSO.LDAPSignIn)
			f.Group("/identities", func() {
				f.Get("", api.SSO.ListIdentities)
				f.Delete("/{identityID}", api.SSO.DeleteIdentity)
			}, api.Auth.Authenticator)
		})

		f.Group("/admin", func() {
			f.Get("/overview", api.Admin.Overview)
			f.Get("/swagger/{path: **}", httpSwagger.Handler(httpSwagger.Layout(httpSwagger.BaseLayout)))
			f.Group("/users", func() {
				f.Combo("").
					Get(api.Admin.ListUsers).
					Post(form.Bind(form.AdminCreateUser{}), api.Admin.CreateUser)
				f.Group("/{userID}", func() {
					f.Combo("").
						Put(form.Bind(form.AdminUpdateUser{}), api.Admin.UpdateUser).
						Delete(api.Admin.DeleteUser)
					f.Put("/admin", form.Bind(form.AdminSetUserAdmin{}), api.Admin.SetUserAdmin)
					f.Put("/status", form.Bind(form.AdminSetUserStatus{}), api.Admin.SetUserStatus)
					f.Put("/password", form.Bind(form.AdminResetPassword{}), api.Admin.ResetUserPassword)
					f.Delete("/sessions", api.Admin.RevokeUserSessions)
				}, api.Admin.Targeter)
			})
			f.Group("/bots", func() {
				f.Combo("").
					Get(api.Admin.ListBots).
					Post(form.Bind(form.CreateBot{}), api.Admin.CreateBot)
				f.Group("/{userID}", func() {
					f.Combo("/avatar").
						Post(
							api.Auth.LimitAvatarUpload,
							binding.MultipartForm(form.UploadAvatar{}, binding.Options{MaxMemory: api.AvatarMaxSize}),
							api.Admin.UploadBotAvatar,
						).
						Delete(api.Admin.RemoveBotAvatar)
					f.Get("", api.Admin.GetBot)
					f.Put("/access", form.Bind(form.UpdateBotAccess{}), api.Admin.UpdateBotAccess)
					f.Post("/token", api.Admin.ResetBotToken)
					f.Put("/owner", form.Bind(form.SetBotOwner{}), api.Admin.SetBotOwner)
				}, api.Admin.BotTargeter)
			})
			f.Group("/projects", func() {
				f.Get("", api.Admin.ListProjects)
				f.Group("/{projectUID}", func() {
					f.Delete("", api.Admin.DeleteProject)
					f.Put("/owner", form.Bind(form.AdminTransferProject{}), api.Admin.TransferProject)
				}, api.Admin.Projecter)
			})
			f.Combo("/settings").
				Get(api.Admin.GetSettings).
				Put(form.Bind(form.UpdateSystemSettings{}), api.Admin.UpdateSettings)
			f.Group("/auth-providers", func() {
				f.Combo("").
					Get(api.Admin.ListAuthProviders).
					Post(form.Bind(form.CreateAuthProvider{}), api.Admin.CreateAuthProvider)
				f.Put("/positions", form.Bind(form.SetAuthProviderPositions{}), api.Admin.SetAuthProviderPositions)
				f.Post("/test", form.Bind(form.TestAuthProvider{}), api.Admin.TestAuthProvider)
				f.Combo("/{providerID}", api.Admin.AuthProviderer).
					Put(form.Bind(form.UpdateAuthProvider{}), api.Admin.UpdateAuthProvider).
					Delete(api.Admin.DeleteAuthProvider)
			})
			f.Group("/ai", func() {
				f.Combo("").
					Get(api.Admin.GetAISettings).
					Put(form.Bind(form.UpdateAISettings{}), api.Admin.UpdateAISettings)
				f.Post("/test", form.Bind(form.UpdateAISettings{}), api.Admin.TestAISettings)
			})
			f.Group("/mail", func() {
				f.Combo("").
					Get(api.Admin.GetMailSettings).
					Put(form.Bind(form.UpdateMailSettings{}), api.Admin.UpdateMailSettings)
				f.Post("/test", form.Bind(form.UpdateMailSettings{}), api.Admin.TestMailSettings)
			})
			f.Group("/field-shortcuts", func() {
				f.Combo("").
					Get(api.Admin.ListFieldShortcuts).
					Post(form.Bind(form.SaveFieldShortcut{}), api.Admin.CreateFieldShortcut)
				f.Post("/test", form.Bind(form.TestFieldShortcut{}), api.Admin.TestFieldShortcut)
				f.Post("/inspect", form.Bind(form.InspectFieldShortcut{}), api.Admin.InspectFieldShortcut)
				f.Post("/install", form.Bind(form.InstallFieldShortcut{}), api.Admin.InstallFieldShortcut)
				f.Combo("/{shortcutUID}", api.Admin.FieldShortcuter).
					Get(api.Admin.GetFieldShortcut).
					Put(form.Bind(form.SaveFieldShortcut{}), api.Admin.UpdateFieldShortcut).
					Delete(api.Admin.DeleteFieldShortcut)
			})
			f.Group("/workflow-plugins", func() {
				f.Combo("").
					Get(api.Admin.ListWorkflowPlugins).
					Post(form.Bind(form.InstallWorkflowPlugin{}), api.Admin.InstallWorkflowPlugin)
				f.Post("/inspect", form.Bind(form.InspectWorkflowPlugin{}), api.Admin.InspectWorkflowPlugin)
				f.Post("/test", form.Bind(form.TestWorkflowPlugin{}), api.Admin.TestWorkflowPlugin)
				f.Group("/{pluginID}", func() {
					f.Combo("").
						Get(api.Admin.GetWorkflowPlugin).
						Delete(api.Admin.UninstallWorkflowPlugin)
					f.Put("/enabled", form.Bind(form.SetWorkflowPluginEnabled{}), api.Admin.SetWorkflowPluginEnabled)
				}, api.Admin.WorkflowPluginer)
			})
			f.Group("/hub", func() {
				f.Get("/updates", api.Admin.CheckHubUpdates)
				f.Get("/packages", api.Admin.ListHubPackages)
				f.Get("/packages/{kind}/{id}", api.Admin.GetHubPackage)
			})
		}, api.Auth.Authenticator, api.Admin.RequireAdmin)

		f.Group("/inbox", func() {
			f.Get("", api.Inbox.List)
			f.Get("/count", api.Inbox.Count)
			f.Get("/ws", api.Inbox.Serve)
			f.Post("/done", form.Bind(form.DoneInbox{}), api.Inbox.Done)
		}, api.Auth.Authenticator)

		// The links tell the titles and the stages of the records to everyone signed in.
		f.Post("/references", api.Auth.TokenAuthenticator, form.Bind(form.ResolveReferences{}), api.Schemaless.ResolveReferences)

		// The MCP server for the agents, the SDK responds 405 to the other methods than POST.
		f.Any("/mcp", api.Auth.TokenOnly, api.MCP.Serve)

		f.Group("/projects", func() {
			f.Combo("").
				Get(api.Project.ListProjects).
				Post(form.Bind(form.CreateProject{}), api.Project.CreateProject)

			f.Group("/{projectUID}", func() {
				f.Combo("").
					Get(api.Project.GetProject).
					Put(canEdit, form.Bind(form.UpdateProject{}), api.Project.UpdateProject).
					Delete(api.Auth.SessionOnly, isOwner, api.Project.DeleteProject)
				f.Put("/owner", api.Auth.SessionOnly, isOwner, form.Bind(form.TransferProjectOwner{}), api.Project.TransferOwner)
				f.Put("/navigation/move", canEdit, form.Bind(form.MoveProjectNavigation{}), api.Project.MoveNavigation)

				f.Group("/members", func() {
					f.Combo("").
						Get(api.Project.ListMembers).
						Post(canManage, form.Bind(form.AddProjectMember{}), api.Project.AddMember)
					f.Post("/resolve", api.Collab.LimitFetchBody, form.Bind(form.ResolveMembers{}), api.Project.ResolveMembers)
					f.Get("/lookup", canManage, api.Project.LookupMemberCandidate)
					f.Get("/bots", canManage, api.Project.SearchMemberBots)
					f.Combo("/{userID}").
						Put(canManage, form.Bind(form.UpdateProjectMember{}), api.Project.UpdateMember).
						Delete(api.Project.RemoveMember)
				})

				f.Get("/ws", api.Auth.SessionOnly, api.Collab.Serve)
				f.Get("/task-metrics", api.Project.TaskMetrics)
				f.Get("/field-shortcuts", api.Shortcut.List)
				f.Get("/events", api.Events.List)
				f.Get("/events/{eventID}", api.Events.Get)
				// The webhooks are credentials, managed in the web app only.
				f.Group("/webhooks", func() {
					f.Combo("").
						Get(api.Webhook.List).
						Post(form.Bind(form.SaveWebhook{}), api.Webhook.Create)
					f.Group("/{webhookUID}", func() {
						f.Combo("").
							Get(api.Webhook.Get).
							Put(form.Bind(form.SaveWebhook{}), api.Webhook.Update).
							Delete(api.Webhook.Delete)
						f.Post("/secret", api.Webhook.RegenerateSecret)
						f.Post("/resume", form.Bind(form.ResumeWebhook{}), api.Webhook.Resume)
						f.Post("/test", api.Webhook.Test)
						f.Get("/deliveries", api.Webhook.ListDeliveries)
						f.Get("/deliveries/{deliveryID}", api.Webhook.GetDelivery)
						f.Post("/deliveries/{deliveryID}/retry", api.Webhook.RetryDelivery)
					}, api.Webhook.Webhooker)
				}, api.Auth.SessionOnly, canManage)

				f.Group("/workflows", func() {
					f.Combo("").
						Get(api.Workflow.List).
						Post(canManage, form.Bind(form.CreateWorkflow{}), api.Workflow.Create)
					f.Group("/{workflowUID}", func() {
						f.Combo("").
							Get(api.Workflow.Get).
							Put(canManage, form.Bind(form.SaveWorkflowDraft{}), api.Workflow.SaveDraft).
							Delete(canManage, api.Workflow.Delete)
						f.Put("/enabled", canManage, form.Bind(form.SetWorkflowEnabled{}), api.Workflow.SetEnabled)
						f.Post("/publish", canManage, form.Bind(form.PublishWorkflow{}), api.Workflow.Publish)
						f.Post("/debug", canManage, form.Bind(form.DebugWorkflow{}), api.Workflow.Debug)
						f.Get("/revisions", api.Workflow.ListRevisions)
						f.Post("/revisions/{version}/rollback", canManage, form.Bind(form.RollbackWorkflow{}), api.Workflow.Rollback)
						f.Get("/runs", api.Workflow.ListRuns)
						f.Get("/runs/{runUID}", api.Workflow.GetRun)
						f.Post("/jobs/{jobID}/retry", canManage, api.Workflow.RetryJob)
						f.Combo("/keys").
							Get(canManage, api.Workflow.ListKeys).
							Post(api.Auth.SessionOnly, canManage, form.Bind(form.CreateWorkflowKey{}), api.Workflow.CreateKey)
						f.Delete("/keys/{keyID}", api.Auth.SessionOnly, canManage, api.Workflow.DeleteKey)
					}, api.Workflow.Workflower)
				}, canEdit)
				f.Get("/workflow-modules", canEdit, api.Workflow.Modules)
				f.Group("/credentials", func() {
					f.Combo("").
						Get(api.Credential.List).
						Post(api.Auth.SessionOnly, canManage, form.Bind(form.SaveCredential{}), api.Credential.Create)
					f.Post("/test", api.Auth.SessionOnly, canManage, form.Bind(form.TestCredential{}), api.Credential.Test)
					f.Group("/{credentialUID}", func() {
						f.Get("", api.Credential.Get)
						f.Post("/requests", middleware.Idempotency, form.Bind(form.SendCredentialRequest{}), api.Credential.SendRequest)
						f.Get("/uses", canManage, api.Credential.ListUses)
						f.Combo("", api.Auth.SessionOnly, canManage).
							Put(form.Bind(form.SaveCredential{}), api.Credential.Update).
							Delete(api.Credential.Delete)
					}, api.Credential.Credentialer)
				}, canEdit)
				f.Get("/attachments/{fileUID}", api.Schemaless.Attachment)

				f.Group("/imports", func() {
					f.Post("", api.Import.LimitUpload, api.Import.Upload)
					f.Group("/{importUID}", func() {
						f.Get("", api.Import.Get)
						f.Post("/start", form.Bind(form.StartImport{}), api.Import.Start)
					}, api.Import.Importer)
				}, canEdit)

				f.Group("/tables", func() {
					f.Combo("").
						Get(api.Schemaless.ListTables).
						Post(canEdit, form.Bind(form.CreateTable{}), api.Schemaless.CreateTable)
					f.Get("/types", api.Schemaless.FieldTypes)

					f.Group("/{tableUID}", func() {
						f.Combo("/share", canManage).
							Get(api.Share.Get).
							Put(api.Share.LimitBody, form.Bind(form.UpdateLinkShare{}), api.Share.Update)
						f.Combo("").
							Get(api.Schemaless.GetTable).
							Put(canEdit, form.Bind(form.UpdateTable{}), api.Schemaless.UpdateTable).
							Delete(canEdit, api.Schemaless.DeleteTable)
						f.Get("/snapshot", api.Collab.GetSnapshot)
						f.Get("/changesets", api.Collab.ListChangesets)
						f.Get("/comment-counts", api.Schemaless.ListCommentCounts)
						f.Get("/views", api.Collab.ListViews)
						f.Get("/shortcut-jobs", api.Shortcut.ListJobs)
						f.Post("/shortcuts/preview", canEdit, form.Bind(form.PreviewFieldShortcut{}), api.Shortcut.Preview)

						f.Group("/fields", func() {
							f.Post("/options/resolve", form.Bind(form.ResolveFieldOptions{}), api.Schemaless.ResolveOptions)
							f.Combo("").
								Get(api.Schemaless.ListFields).
								Post(canEdit, form.Bind(form.CreateFields{}), api.Schemaless.CreateFields)

							f.Group("/{fieldUID}", func() {
								f.Combo("").
									Put(canEdit, form.Bind(form.UpdateField{}), api.Schemaless.UpdateField).
									Delete(canEdit, api.Schemaless.DeleteField)
								f.Put("/position", canEdit, form.Bind(form.UpdateFieldPosition{}), api.Schemaless.UpdateFieldPosition)
								f.Post("/shortcut/run", canEdit, form.Bind(form.RunFieldShortcut{}), api.Shortcut.Run)
								f.Post("/attachments", canEdit, api.Schemaless.LimitAttachmentUpload, api.Schemaless.UploadAttachment)
							}, api.Schemaless.Fielder)
						})

						// Record API routes.
						f.Group("/records", func() {
							f.Combo("").
								Get(api.Schemaless.ListRecords).
								Post(canEdit, middleware.Idempotency, form.Bind(form.CreateRecord{}), api.Schemaless.CreateRecord)
							f.Post("/batch", canEdit, middleware.Idempotency, form.Bind(form.BatchCreateRecords{}), api.Schemaless.BatchCreateRecords)
							f.Post("/query", form.Bind(form.QueryRecords{}), api.Schemaless.QueryRecords)
							f.Post("/fetch", api.Collab.LimitFetchBody, form.Bind(form.FetchRecords{}), api.Collab.FetchRecords)
							f.Group("/{recordUID}", func() {
								f.Combo("").
									Get(api.Schemaless.GetRecord).
									Put(canEdit, middleware.Idempotency, form.Bind(form.UpdateRecord{}), api.Schemaless.UpdateRecord).
									Patch(canEdit, middleware.Idempotency, form.Bind(form.PatchRecord{}), api.Schemaless.PatchRecord).
									Delete(canEdit, api.Schemaless.DeleteRecord)
								// Any member may read and post comments, including the viewers.
								f.Group("/comments", func() {
									f.Combo("").
										Get(api.Schemaless.ListComments).
										Post(middleware.Idempotency, form.Bind(form.CreateRecordComment{}), api.Schemaless.CreateComment)
									f.Combo("/{commentID}", api.Schemaless.Commenter).
										Get(api.Schemaless.GetComment).
										Put(form.Bind(form.UpdateRecordComment{}), api.Schemaless.UpdateComment).
										Delete(api.Schemaless.DeleteComment)
									f.Post("/{commentID}/resolve", form.Bind(form.ResolveAttention{}), api.Schemaless.Commenter, api.Schemaless.ResolveAttention)
								})
								// They are requests to the writers of the fields, so any member may make them, as with the comments.
								f.Post("/requests", middleware.Idempotency, form.Bind(form.RequestRecord{}), api.Schemaless.RequestRecord)
								f.Get("/reference", api.Schemaless.GetRecordReference)
								f.Get("/task-metrics", api.Schemaless.TaskMetrics)
								f.Get("/changes", api.Schemaless.ListChanges)
								f.Get("/changes/{changeID}", api.Schemaless.GetChange)
								f.Get("/timeline", api.Schemaless.Timeline)
							}, api.Schemaless.Recorder)
						})
					}, api.Schemaless.Tabler)
				})
			}, api.Project.Projecter)
		}, api.Auth.TokenAuthenticator)
	})

	// The API-triggered workflows live under a separate prefix, so they never shadow /_, /- and the frontend pages.
	f.Any("/api/{projectUID}/{path: **}", func(ctx appcontext.Context) {
		workflowEngine.Serve(ctx.ResponseWriter(), ctx.Request().Request, ctx.Param("projectUID"), "/"+ctx.Param("path"), ctx.IP())
	})

	f.Group("/-", func() {
		f.Get("/healthz", healthz.Handler().ServeHTTP)
		f.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
			if opts.Runtime != nil {
				if err := opts.Runtime.Ready(r.Context()); err != nil {
					http.Error(w, "Not ready", http.StatusServiceUnavailable)
					return
				}
			}

			w.WriteHeader(http.StatusOK)
		})
		if opts.MetricsHandler != nil {
			f.Get("/metrics", opts.MetricsHandler.ServeHTTP)
		}
	})

	f.NotFound(frontendHandler.ServeHTTP)
	return f
}

// staticAssets serves the bundled static files before the other middlewares.
func staticAssets(frontendHandler http.Handler) flamego.Handler {
	return func(c flamego.Context) {
		// Static files must not receive the language cookie, which bypasses CDN caching.
		if strings.HasPrefix(c.Request().URL.Path, "/assets/") || c.Request().URL.Path == "/favicon.ico" {
			frontendHandler.ServeHTTP(c.ResponseWriter(), c.Request().Request)
		}
	}
}
