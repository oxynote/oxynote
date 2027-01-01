package server

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	orgCore "github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// _requestTimeout bounds the processing of a single HTTP request.
	_requestTimeout = 30 * time.Second

	// _corsMaxAgeSeconds is how long browsers may cache CORS preflight
	// responses.
	_corsMaxAgeSeconds = 300
)

// wsRouter prepares all websocket routes/topics.
func (s *Server) wsRouter() *wsserver.Router {
	r := wsserver.NewRouter()
	binderFn := wsMetricsBinder(r, s.fc)

	// version
	binderFn("ping@version",
		s.bindVersionPing,
	)

	// documents
	binderFn("change@document-tree",
		func(tpc wsserver.Topic) {
			s.handlers.document.BindTreeChange(tpc)
		},
	)

	binderFn("change@tag-tree",
		func(tpc wsserver.Topic) {
			s.handlers.tag.BindTreeChange(tpc)
		},
	)

	binderFn("change@access",
		func(tpc wsserver.Topic) {
			s.handlers.access.BindOrgAccessChange(tpc)
		},
	)

	binderFn("change@variables",
		func(tpc wsserver.Topic) {
			s.handlers.variable.BindChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.comments",
		func(tpc wsserver.Topic) {
			s.handlers.comment.BindCommentsChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.metadata",
		func(tpc wsserver.Topic) {
			s.handlers.document.BindMetadataChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.reviewers",
		func(tpc wsserver.Topic) {
			s.handlers.document.BindReviewersChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.access",
		func(tpc wsserver.Topic) {
			s.handlers.access.BindDocumentAccessChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.tags",
		func(tpc wsserver.Topic) {
			s.handlers.tag.BindBranchTagsChange(tpc)
		},
	)

	binderFn("change@documents.{documentId}.hooks",
		func(tpc wsserver.Topic) {
			s.handlers.hook.BindHooksChange(tpc)
		},
	)

	// slack messages
	binderFn("post@slack.messages",
		func(tpc wsserver.Topic) {
			s.handlers.slack.BindPostMessage(tpc)
		},
	)

	// notifications
	binderFn("creation@notifications",
		func(tpc wsserver.Topic) {
			s.handlers.notification.BindNotifications(tpc)
		},
	)

	return r
}

// httpRouter prepares all http routes.
func (s *Server) httpRouter() chi.Router {
	r := chi.NewRouter()

	r.Use(httpserver.Timeout(_requestTimeout))
	r.Use(httpserver.Recoverer(s.log))
	r.MethodNotAllowed(httpserver.MethodNotAllowed(s.log))
	r.NotFound(httpserver.NotFound(s.log))
	r.Use(wrapMetrics(s.fc))

	r.Route("/api", func(sr chi.Router) {
		sr.Mount("/", s.router())

		// The MCP surface authenticates with OAuth bearer tokens
		// through its own middleware, so it mounts outside the
		// cookie-session subtree.
		if s.handlers.mcp != nil {
			sr.Mount("/mcp", s.handlers.mcp)
		}

		// Third parties deliver here, so this subtree has to stay
		// reachable through the front door — unlike /x below.
		sr.Mount("/apps", s.appsRouter())

		// Note that private routes are not protected by any
		// authentication middlewares (a reverse proxy like Caddy
		// should handle that), except the branch operations
		// auth-realtime forwards on a person's behalf.
		sr.Mount("/x", s.internalRouter())
	})

	return r
}

// internalRouter prepares all super admin routes.
func (s *Server) internalRouter() chi.Router {
	r := chi.NewRouter()

	r.Get("/version", s.fetchVersion)
	r.Get("/capabilities", s.fetchCapabilities)
	r.Mount("/debug", middleware.Profiler())
	r.Handle("/metrics", promhttp.InstrumentMetricHandler(
		s.fc, promhttp.HandlerFor(s.fc, promhttp.HandlerOpts{CoalesceGather: true}),
	))

	r.Post("/organizations/{organizationId}/initialize", s.handlers.organization.InitializeOrganization)
	r.Post("/organizations/{organizationId}/teardown", s.handlers.organization.TeardownOrganization)
	r.Post("/organizations/{organizationId}/members/{userId}/leave", s.handlers.organization.LeaveOrganization)
	r.Post("/organizations/{organizationId}/trees/refresh", s.handlers.access.RefreshTrees)

	r.Route("/documents/{documentId}", func(sr chi.Router) {
		sr.Get("/branches", s.handlers.document.FetchDocumentBranchesUnsafe)
		sr.Route("/branch/{branchId}", func(ssr chi.Router) {
			ssr.Get("/", s.handlers.document.FetchDocumentBranchByIDUnsafe)
			ssr.Put("/", s.handlers.document.UpdateDocumentBranchByIDUnsafe)
		})

		// the branch operations that read or rewrite a branch's stored
		// content, or remove a branch editors may still be connected to.
		// They are internal so that only auth-realtime, which first stores
		// what the editors still hold and afterwards drops the connections
		// a change invalidated, can start one — yet they act for a person,
		// so the session it forwards is required and authorizes the change
		// exactly as on the public surface.
		sr.Group(func(ssr chi.Router) {
			ssr.Use(auth.Middleware(s.log, s.opts.Auth, s.client))
			ssr.Use(s.handlers.document.RequireDocumentAccess)
			ssr.Use(s.handlers.document.RequireDocumentRole(accessCore.RoleEditor))
			ssr.Put("/merge", s.handlers.document.MergeBranches)
			ssr.Post("/branches", s.handlers.document.CreateDocumentBranch)
			ssr.Put("/branches/{branchId}", s.handlers.document.UpdateDocumentBranch)
			ssr.Delete("/branches/{branchId}", s.handlers.document.DeleteDocumentBranch)
		})
	})

	r.Post("/email", s.handlers.email.SendEmail)

	return r
}

// appsRouter prepares the routes GitHub and Slack call directly: webhook
// deliveries and the Slack install callback. They carry no session — each
// request proves itself with the provider's request signature or with an
// encrypted state parameter — and third parties reach them through the same
// front door as the rest of the API, which is why they cannot live on the
// internal surface the reverse proxy blocks.
func (s *Server) appsRouter() chi.Router {
	r := chi.NewRouter()

	r.Route("/github", func(sr chi.Router) {
		sr.Use(s.handlers.github.VerifySignature)
		sr.Post("/events", s.handlers.github.HandleEvent)
	})

	r.Route("/slack", func(sr chi.Router) {
		sr.Get("/install", s.handlers.slack.InstallApp)

		sr.Group(func(ssr chi.Router) {
			ssr.Use(s.handlers.slack.VerifySignature)
			ssr.Post("/events", s.handlers.slack.HandleEvent)
			ssr.Post("/commands", s.handlers.slack.HandleCommand)
			ssr.Post("/slash", s.handlers.slack.HandleSlashCommand)
		})
	})

	return r
}

// router prepares all main application routes.
func (s *Server) router() chi.Router { //nolint:maintidx // a flat route table grows by length, not by complexity
	r := chi.NewRouter()

	s.setupCORS(r)
	r.Use(auth.Middleware(s.log, s.opts.Auth, s.client))

	// a route without a check is open to every member. Under a document,
	// RequireDocumentAccess hides what the member cannot see, and editor
	// routes name the least role they need on it.
	requireOwner := auth.RequireRole(s.log, s.db, orgCore.RoleOwner)
	requireDocumentEditor := s.handlers.document.RequireDocumentRole(accessCore.RoleEditor)
	requireTagManager := auth.RequireResourceManager(s.log, s.db, accessCore.ResourceTags)
	requireVariableManager := auth.RequireResourceManager(s.log, s.db, accessCore.ResourceVariables)
	requireDataSourceManager := auth.RequireResourceManager(s.log, s.db, accessCore.ResourceDataSources)

	r.Handle("/ws", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ws.ServeHTTP(w, r)
	}))

	r.Get("/capabilities", s.fetchCapabilities)
	r.Get("/releases/latest", s.fetchLatestRelease)

	r.Route("/github", func(sr chi.Router) {
		// the status endpoint stays available when the GitHub App is not
		// configured: it is the capability signal for the frontend.
		sr.Get("/", s.handlers.github.CheckInstallation)

		sr.Group(func(ssr chi.Router) {
			ssr.Use(requireOwner)
			ssr.Use(s.handlers.github.RequireConfigured)
			ssr.Delete("/", s.handlers.github.DisconnectOrganization)
			ssr.Get("/install", s.handlers.github.FetchInstall)
			ssr.Get("/connect", s.handlers.github.ConnectOrganization)
		})

		sr.Group(func(ssr chi.Router) {
			ssr.Use(s.handlers.github.RequireConfigured)
			ssr.Route("/repositories", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.github.FetchRepositories)
				sssr.Route("/{repository}", func(ssssr chi.Router) {
					ssssr.Get("/branches", s.handlers.github.FetchRepositoryBranches)
					ssssr.Get("/tree", s.handlers.github.FetchRepositoryTree)
				})
			})
		})
	})

	// the image and logo routes are mounted on user.ImagePathFormat,
	// org.LogoPath and group.ImagePathFormat: the rows store those paths.
	r.Route("/users", func(sr chi.Router) {
		sr.Put("/image", s.handlers.user.UploadUserImage)
		sr.Get("/{userId}/image", s.handlers.user.RetrieveUserImage)
		sr.Get("/spotlights", s.handlers.user.FetchUserSpotlights)
		sr.Put("/spotlights", s.handlers.user.UpdateUserSpotlights)
	})
	r.Route("/organizations/logo", func(sr chi.Router) {
		sr.With(requireOwner).Put("/", s.handlers.organization.UploadOrganizationLogo)
		sr.Get("/", s.handlers.organization.RetrieveOrganizationLogo)
	})
	r.Route("/access/resources", func(sr chi.Router) {
		sr.Get("/", s.handlers.access.FetchResourceManagers)
		sr.With(requireOwner).Put("/{resource}", s.handlers.access.UpdateResourceManagers)
	})
	r.Route("/access-groups", func(sr chi.Router) {
		sr.Get("/", s.handlers.accessGroup.FetchAccessGroups)
		sr.With(requireOwner).Post("/", s.handlers.accessGroup.CreateAccessGroup)
		sr.Route("/{groupId}", func(ssr chi.Router) {
			ssr.Get("/image", s.handlers.accessGroup.RetrieveAccessGroupImage)

			ssr.Group(func(sssr chi.Router) {
				sssr.Use(requireOwner)
				sssr.Put("/", s.handlers.accessGroup.UpdateAccessGroup)
				sssr.Delete("/", s.handlers.accessGroup.DeleteAccessGroup)
				sssr.Put("/members", s.handlers.accessGroup.UpdateAccessGroupMembers)
				sssr.Put("/image", s.handlers.accessGroup.UploadAccessGroupImage)
			})
		})
	})

	r.Route("/slack", func(sr chi.Router) {
		// the status endpoint stays available when the Slack App is not
		// configured: it is the capability signal for the frontend.
		sr.Get("/", s.handlers.slack.CheckInstallation)

		sr.Group(func(ssr chi.Router) {
			ssr.Use(requireOwner)
			ssr.Use(s.handlers.slack.RequireConfigured)
			ssr.Delete("/", s.handlers.slack.DisconnectOrganization)
			ssr.Get("/install", s.handlers.slack.FetchInstall)
			ssr.Get("/connect", s.handlers.slack.ConnectOrganization)
		})

		sr.Group(func(ssr chi.Router) {
			ssr.Use(s.handlers.slack.RequireConfigured)
			ssr.Get("/messages", s.handlers.slack.FetchMessages)
			ssr.Route("/users", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.slack.FetchUserLink)
				sssr.Put("/settings", s.handlers.slack.UpdateUserLink)
				sssr.Delete("/", s.handlers.slack.DeleteUserLink)
				sssr.Get("/link", s.handlers.slack.LinkUser)
			})
		})
	})

	r.Route("/notifications", func(sr chi.Router) {
		sr.Get("/", s.handlers.notification.FetchManyNotifications)
		sr.Get("/count", s.handlers.notification.FetchNotificationsCount)
		sr.Put("/read-status", s.handlers.notification.MarkReadManyNotifications)
	})

	r.Get("/mcp-tools", s.handlers.mcpClient.FetchMCPTools)
	r.Route("/mcp-clients", func(sr chi.Router) {
		sr.Get("/self", s.handlers.mcpClient.FetchMCPClients)
		sr.Put("/{clientId}", s.handlers.mcpClient.UpdateMCPClient)
	})

	r.Route("/data-sources", func(sr chi.Router) {
		sr.Get("/", s.handlers.datasource.FetchDataSources)
		sr.With(requireDataSourceManager).Post("/", s.handlers.datasource.CreateDataSource)
		sr.Route("/{dataSourceId}", func(ssr chi.Router) {
			ssr.Get("/", s.handlers.datasource.FetchDataSource)
			ssr.With(requireDataSourceManager).Put("/", s.handlers.datasource.UpdateDataSource)
			ssr.With(requireDataSourceManager).Delete("/", s.handlers.datasource.DeleteDataSource)
			ssr.With(requireDataSourceManager).Get("/connection", s.handlers.datasource.TestDataSourceConnection)
			ssr.Get("/query", s.handlers.datasource.QueryDataSource)
			ssr.Route("/logs", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.datasource.FetchDataSourceLogs)
				sssr.Get("/volume", s.handlers.datasource.FetchDataSourceLogVolume)
				sssr.Route("/fields", func(ssssr chi.Router) {
					ssssr.Get("/", s.handlers.datasource.FetchDataSourceLogFields)
					ssssr.Get("/{field}/values", s.handlers.datasource.FetchDataSourceLogFieldValues)
				})
			})
			ssr.Route("/traces", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.datasource.FetchDataSourceTraces)
				sssr.Get("/{traceId}", s.handlers.datasource.FetchDataSourceTrace)
				sssr.Route("/fields", func(ssssr chi.Router) {
					ssssr.Get("/", s.handlers.datasource.FetchDataSourceTraceFields)
					ssssr.Get("/{field}/values", s.handlers.datasource.FetchDataSourceTraceFieldValues)
				})
			})
			ssr.Route("/metrics", func(sssr chi.Router) {
				sssr.Get("/metadata", s.handlers.datasource.FetchDataSourceMetricMetadata)
				sssr.Get("/series", s.handlers.datasource.FetchDataSourceMetricSeries)
				sssr.Route("/labels", func(ssssr chi.Router) {
					ssssr.Get("/", s.handlers.datasource.FetchDataSourceMetricLabelNames)
					ssssr.Get("/{label}/values", s.handlers.datasource.FetchDataSourceMetricLabelValues)
				})
			})
			ssr.Route("/sql", func(sssr chi.Router) {
				sssr.Get("/metadata", s.handlers.datasource.FetchSQLMetadata)
				sssr.Get("/query-labels", s.handlers.datasource.FetchSQLQueryLabels)
			})
		})
	})

	r.Get("/ai/chat", s.handlers.ai.HandleChat)

	r.Route("/documents", func(sr chi.Router) {
		sr.Get("/search", s.handlers.document.SearchDocuments)
		sr.Get("/recent", s.handlers.document.FetchRecentlyViewedDocuments)
		sr.Post("/", s.handlers.document.CreateDocument)
		sr.Post("/import", s.handlers.document.ImportDocuments)
		sr.Route("/{documentId}", func(ssr chi.Router) {
			ssr.Use(s.handlers.document.RequireDocumentAccess)
			ssr.Get("/access", s.handlers.document.VerifyDocumentAccess)
			ssr.Route("/access/rules", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.access.FetchDocumentRules)
				sssr.Put("/", s.handlers.access.UpdateDocumentRules)
				sssr.Delete("/", s.handlers.access.DeleteDocumentRules)
			})
			ssr.Get("/maintainers", s.handlers.document.FetchDocumentMaintainers)
			ssr.Delete("/", s.handlers.document.DeleteDocument)
			ssr.Post("/duplicate", s.handlers.document.DuplicateDocument)
			ssr.Get("/activity", s.handlers.activity.FetchDocumentActivity)
			ssr.Route("/branches", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.document.FetchDocumentBranches)
				sssr.Route("/{branchId}", func(ssssr chi.Router) {
					ssssr.Get("/history/{historyEntryId}", s.handlers.history.FetchDocumentHistoryEntry)
					ssssr.Put("/review-approve", s.handlers.document.UpdateBranchReviewApproval)
					ssssr.Get("/views", s.handlers.document.FetchDocumentBranchViews)
					ssssr.Post("/views", s.handlers.document.RecordDocumentBranchView)
					ssssr.Get("/search", s.handlers.document.SearchDocumentBranch)
					ssssr.Post("/blocks/{blockUid}/run", s.handlers.block.RunBlock)
					ssssr.Route("/reviewers", func(sssssr chi.Router) {
						sssssr.Get("/", s.handlers.document.FetchBranchReviewers)
						sssssr.With(requireDocumentEditor).Post("/", s.handlers.document.RequestBranchReviewer)
						sssssr.With(requireDocumentEditor).Delete("/", s.handlers.document.RemoveBranchReviewer)
					})
					ssssr.Route("/tags", func(sssssr chi.Router) {
						sssssr.Get("/", s.handlers.tag.FetchBranchTags)
						sssssr.With(requireDocumentEditor).Post("/", s.handlers.tag.AssignBranchTag)
						sssssr.With(requireDocumentEditor).Delete("/{tagId}", s.handlers.tag.UnassignBranchTag)
					})
				})
			})
			ssr.Route("/hooks", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.hook.FetchDocumentHooks)
				sssr.With(requireDocumentEditor).Post("/", s.handlers.hook.CreateDocumentHook)
				sssr.Route("/{hookId}", func(ssssr chi.Router) {
					ssssr.Use(requireDocumentEditor)
					ssssr.Put("/", s.handlers.hook.UpdateDocumentHook)
					ssssr.Delete("/", s.handlers.hook.DeleteDocumentHook)
					ssssr.Put("/reset", s.handlers.hook.ResetDocumentHook)
				})
			})
			ssr.Route("/files", func(sssr chi.Router) {
				sssr.With(requireDocumentEditor).Post("/", s.handlers.files.UploadDocumentFile)
				sssr.Get("/{ref}", s.handlers.files.RetrieveDocumentFile)
			})

			ssr.Route("/comments", func(sssr chi.Router) {
				sssr.Get("/", s.handlers.comment.FetchDocumentComments)
				// TODO: let viewers comment once a comment's anchor can be
				// written without editing the document. The anchor is a mark
				// a read-only connection cannot write, and resolving removes
				// it.
				sssr.With(requireDocumentEditor).Post("/", s.handlers.comment.CreateDocumentComment)
				sssr.Route("/{commentId}", func(ssssr chi.Router) {
					ssssr.Get("/", s.handlers.comment.FetchDocumentComment)
					ssssr.With(requireDocumentEditor).Put("/", s.handlers.comment.UpdateDocumentComment)
					ssssr.With(requireDocumentEditor).Put("/status", s.handlers.comment.UpdateDocumentCommentStatus)
					ssssr.With(requireDocumentEditor).Delete("/", s.handlers.comment.DeleteDocumentComment)
					ssssr.Route("/replies", func(sssssr chi.Router) {
						sssssr.Use(requireDocumentEditor)
						sssssr.Post("/", s.handlers.comment.CreateDocumentCommentReply)
						sssssr.Route("/{replyId}", func(ssssssr chi.Router) {
							ssssssr.Put("/", s.handlers.comment.UpdateDocumentCommentReply)
							ssssssr.Delete("/", s.handlers.comment.DeleteDocumentCommentReply)
						})
					})
				})
			})
		})

		sr.Route("/tree", func(ssr chi.Router) {
			ssr.Put("/", s.handlers.document.UpdateDocumentTree)
			ssr.Get("/", s.handlers.document.FetchDocumentTree)
		})
	})

	r.Route("/variables", func(sr chi.Router) {
		sr.With(requireVariableManager).Post("/", s.handlers.variable.CreateVariable)
		sr.Route("/tree", func(ssr chi.Router) {
			ssr.Get("/", s.handlers.variable.FetchVariableTree)
			ssr.With(requireVariableManager).Put("/", s.handlers.variable.UpdateVariableTree)
		})
		sr.Route("/groups", func(ssr chi.Router) {
			ssr.Use(requireVariableManager)
			ssr.Post("/", s.handlers.variable.CreateVariableGroup)
			ssr.Put("/tree", s.handlers.variable.UpdateVariableGroupTree)
			ssr.Put("/{groupId}", s.handlers.variable.UpdateVariableGroup)
			ssr.Delete("/{groupId}", s.handlers.variable.DeleteVariableGroup)
		})
		sr.Route("/{variableId}", func(ssr chi.Router) {
			ssr.With(requireVariableManager).Put("/", s.handlers.variable.UpdateVariable)
			ssr.With(requireVariableManager).Delete("/", s.handlers.variable.DeleteVariable)
			ssr.With(requireVariableManager).Put("/default", s.handlers.variable.SetVariableDefault)
			ssr.Put("/value", s.handlers.variable.SetVariableValue)
			ssr.Delete("/value", s.handlers.variable.ResetVariableValue)
		})
	})

	r.Route("/tags", func(sr chi.Router) {
		sr.With(requireTagManager).Post("/", s.handlers.tag.CreateTag)
		sr.With(requireTagManager).Put("/{tagId}", s.handlers.tag.UpdateTag)
		sr.Put("/{tagId}/visibility", s.handlers.tag.SetTagVisibility)
		sr.With(requireTagManager).Delete("/{tagId}", s.handlers.tag.DeleteTag)
		sr.Route("/tree", func(ssr chi.Router) {
			ssr.Get("/", s.handlers.tag.FetchTagTree)
			ssr.With(requireTagManager).Put("/", s.handlers.tag.UpdateTagTree)
		})
	})

	return r
}

// setupCORS sets up CORS middleware for the server.
func (s *Server) setupCORS(r *chi.Mux) {
	if len(s.opts.Origins) == 0 {
		s.log.Info("CORS is disabled")
		return
	}

	c := cors.New(cors.Options{
		AllowedOrigins: s.opts.Origins,
		AllowedHeaders: []string{
			"Origin",
			"Accept",
			"Content-Type",
			"Cookie",
			"User-Agent",
		},
		ExposedHeaders: []string{
			"Location",
		},
		AllowedMethods: []string{
			http.MethodHead,
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
		},
		AllowCredentials: true,
		MaxAge:           _corsMaxAgeSeconds,
		Debug:            true,
	})

	c.Log = slog.NewLogLogger(s.log.Handler(), slog.LevelDebug)

	r.Use(c.Handler)
}
