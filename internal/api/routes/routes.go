package routes

import (
	"ogaos-backend/internal/platform"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	handlerAdminAuth "ogaos-backend/internal/api/handlers/admin_auth"
	handlerAdminBusiness "ogaos-backend/internal/api/handlers/admin_business"
	handlerAttendance "ogaos-backend/internal/api/handlers/attendance"
	handlerAuth "ogaos-backend/internal/api/handlers/auth"
	handlerBusiness "ogaos-backend/internal/api/handlers/business"
	handlerCoupon "ogaos-backend/internal/api/handlers/coupon"
	handlerCustomer "ogaos-backend/internal/api/handlers/customer"
	handlerDebt "ogaos-backend/internal/api/handlers/debt"
	handlerDigital "ogaos-backend/internal/api/handlers/digital"
	handlerEntitlement "ogaos-backend/internal/api/handlers/entitlement"
	handlerEvents "ogaos-backend/internal/api/handlers/events"
	handlerExpense "ogaos-backend/internal/api/handlers/expense"
	handlerFees "ogaos-backend/internal/api/handlers/fees"
	handlerHealth "ogaos-backend/internal/api/handlers/health"
	handlerInvoice "ogaos-backend/internal/api/handlers/invoice"
	handlerLocation "ogaos-backend/internal/api/handlers/location"
	handlerPayout "ogaos-backend/internal/api/handlers/payout"
	handlerProduct "ogaos-backend/internal/api/handlers/product"
	handlerPublic "ogaos-backend/internal/api/handlers/public"
	handlerQuickSale "ogaos-backend/internal/api/handlers/quicksale"
	handlerRecruitment "ogaos-backend/internal/api/handlers/recruitment"
	handlerReports "ogaos-backend/internal/api/handlers/reports"
	handlerSale "ogaos-backend/internal/api/handlers/sale"
	handlerStore "ogaos-backend/internal/api/handlers/store"
	handlerSubscription "ogaos-backend/internal/api/handlers/subscription"
	handlerWebhook "ogaos-backend/internal/api/handlers/webhook"
	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/config"
	"ogaos-backend/internal/entitlement"
	pkgPaystack "ogaos-backend/internal/external/paystack"
	"ogaos-backend/internal/tickets"
)

func SetupAuthRoutes(
	r *gin.Engine,
	cfg *config.Config,
	db *gorm.DB,
	redisClient *goredis.Client,
	authHandler *handlerAuth.Handler,
	healthHandler *handlerHealth.Handler,
	locationHandler *handlerLocation.Handler,
	businessHandler *handlerBusiness.Handler,
	customerHandler *handlerCustomer.Handler,
	productHandler *handlerProduct.Handler,
	saleHandler *handlerSale.Handler,
	invoiceHandler *handlerInvoice.Handler,
	expenseHandler *handlerExpense.Handler,
	debtHandler *handlerDebt.Handler,
	storeHandler *handlerStore.Handler,
	recruitmentHandler *handlerRecruitment.Handler,
	digitalHandler *handlerDigital.Handler,
	webhookHandler *handlerWebhook.Handler,
	couponHandler *handlerCoupon.Handler,
	subscriptionHandler *handlerSubscription.Handler,
	adminAuthHandler *handlerAdminAuth.Handler,
	adminBusinessHandler *handlerAdminBusiness.Handler,
	publicHandler *handlerPublic.Handler,
	payoutHandler *handlerPayout.Handler,
) {
	userSecret := []byte(cfg.JWTSecret)
	adminSecret := []byte(cfg.AdminJWTSecret)

	_ = r.SetTrustedProxies(nil)
	// Order matters: correlation ID first, then the response standards
	// (panic recovery, safe error envelopes, success messages), then logging.
	r.Use(
		middleware.RequestID(),
		middleware.ResponseStandards(),
		middleware.AccessLog(),
		middleware.CORSMiddleware(cfg.AllowedOrigins),
		middleware.RequestSafety(db),
	)
	r.NoRoute(middleware.NoRoute)
	r.GET("/health", healthHandler.Check)

	webhooks := r.Group("/webhooks")
	{
		webhooks.POST("/paystack", webhookHandler.Paystack)
		webhooks.POST("/flutterwave", webhookHandler.Flutterwave)
	}

	v1 := r.Group("/api/v1")

	authGroup := v1.Group("/auth")
	authGroup.Use(middleware.SharedLimit(db, "auth", 20, time.Minute))
	{
		authGroup.POST("/register",
			middleware.UserRegisterRateLimiter(redisClient),
			authHandler.Register,
		)
		authGroup.POST("/login",
			middleware.UserLoginRateLimiter(redisClient),
			authHandler.Login,
		)
		authGroup.POST("/refresh", authHandler.Refresh)
		authGroup.POST("/logout", authHandler.Logout)
		authGroup.POST("/verify",
			middleware.UserVerifyEmailRateLimiter(redisClient),
			authHandler.VerifyEmail,
		)
		authGroup.POST("/resend-verification",
			middleware.UserResendVerificationRateLimiter(redisClient),
			authHandler.ResendVerification,
		)
		authGroup.POST("/forgot-password",
			middleware.PasswordResetRateLimiter(db, "forgot", 10, 3, 15*time.Minute),
			authHandler.ForgotPassword,
		)
		authGroup.POST("/reset-password",
			middleware.PasswordResetRateLimiter(db, "reset", 20, 0, 15*time.Minute),
			authHandler.ResetPassword,
		)
	}

	locGroup := v1.Group("/locations")
	{
		locGroup.GET("/states", locationHandler.GetStates)
		locGroup.GET("/lgas", locationHandler.GetLGAs)
	}

	// Packages, features and per-business access (Phase 4).
	entitlementHandler := handlerEntitlement.NewHandler(db)

	// Event ticketing (stateless service; the webhook has its own instance).
	eventsHandler := handlerEvents.NewHandler(db, tickets.NewService(db, pkgPaystack.NewClient(cfg.PaystackSecretKey), cfg.FrontendURL))

	public := v1.Group("/public")
	{
		public.GET("/events/:slug", eventsHandler.PublicEvent)
		public.POST("/events/:slug/orders", middleware.PasswordResetRateLimiter(db, "ticket-order", 30, 10, 15*time.Minute), eventsHandler.PublicOrder)
		public.POST("/ticket-orders/:reference/confirm", middleware.PasswordResetRateLimiter(db, "ticket-confirm", 120, 0, 15*time.Minute), eventsHandler.PublicConfirm)
		public.GET("/tickets/:token", eventsHandler.PublicTickets)

		public.GET("/plans", entitlementHandler.PublicPlans)
		public.GET("/business/search", publicHandler.SearchBusinesses)

		public.GET("/business/:slug", businessHandler.GetPublicProfile)
		public.GET("/business/:slug/keywords", businessHandler.GetPublicKeywords)
		public.GET("/keywords/suggestions", businessHandler.SuggestPublicKeywords)

		public.GET("/business/:slug/full", publicHandler.GetFullBusinessPage)

		public.GET("/digital-store/:slug", digitalHandler.ListPublicStore)
		public.GET("/digital-store/product/:slug", digitalHandler.GetPublicStoreProduct)
		public.POST("/digital-store/:id/initialize-payment", digitalHandler.InitializePayment)
		public.GET("/digital-orders/:order_id/fulfillment", digitalHandler.GetFulfillment)
		public.GET("/digital-downloads/:token", digitalHandler.DownloadByToken)

		public.GET("/business/:slug/products", digitalHandler.ListPublicProducts)
		public.GET("/store/:slug", digitalHandler.GetPublicProduct)
		public.GET("/orders/:order_id/fulfillment", digitalHandler.GetFulfillment)
		public.GET("/orders/:order_id/download", digitalHandler.GetDownload)
		public.GET("/downloads/:token", digitalHandler.DownloadByToken)

		public.GET("/jobs", recruitmentHandler.ListPublicJobs)
		public.GET("/jobs/:slug", recruitmentHandler.GetPublicJob)
		public.POST("/jobs/:id/apply", recruitmentHandler.Apply)
		public.POST("/assessment/:app_id/submit", recruitmentHandler.SubmitAssessment)

		public.GET("/invoices/:token", invoiceHandler.GetPublic)
		public.GET("/invoices/:token/pdf", invoiceHandler.DownloadPublicPDF)
	}

	protected := v1.Group("")
	protected.Use(middleware.AuthMiddleware(userSecret), middleware.ActiveAccount(db, false), middleware.SharedLimit(db, "user", 180, time.Minute), middleware.DurableWrites(db))

	protected.GET("/auth/me", authHandler.WhoAmI)

	biz := protected.Group("/business")
	biz.Use(middleware.RequireRole(middleware.RoleOwner))
	{
		biz.GET("/me", businessHandler.Get)
		biz.PATCH("/me", businessHandler.Update)
		biz.POST("/me/logo", businessHandler.UploadLogo)
		biz.PATCH("/me/visibility", businessHandler.SetVisibility)
		biz.POST("/me/gallery", businessHandler.AddGalleryImage)
		biz.DELETE("/me/gallery/:index", businessHandler.RemoveGalleryImage)
		biz.PATCH("/me/storefront-video", businessHandler.SetStorefrontVideo)
		biz.GET("/me/keywords", businessHandler.GetKeywords)
		biz.PUT("/me/keywords", businessHandler.SetKeywords)
	}

	staffGroup := protected.Group("/staff")
	staffGroup.Use(middleware.RequireRole(middleware.RoleOwner))
	{
		staffGroup.POST("",
			middleware.SubscriptionGuard(db, "staff_management"),
			middleware.LimitGuard(db, "staff"),
			authHandler.CreateStaff,
		)
		staffGroup.GET("", authHandler.ListStaff)
		staffGroup.DELETE("/:id", authHandler.DeactivateStaff)
	}

	stores := protected.Group("/stores")
	stores.Use(middleware.SubscriptionGuard(db, "stores"))
	{
		stores.POST("", middleware.RequireRole(middleware.RoleOwner), middleware.LimitGuard(db, "stores"), storeHandler.Create)
		stores.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), storeHandler.List)
		stores.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), storeHandler.Get)
		stores.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner), storeHandler.Update)
		stores.PATCH("/:id/default", middleware.RequireRole(middleware.RoleOwner), storeHandler.SetDefault)
		stores.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), storeHandler.Delete)
	}

	customers := protected.Group("/customers")
	{
		customers.POST("",
			middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff),
			middleware.SubscriptionGuard(db, "customers_basic"),
			middleware.LimitGuard(db, "customers"),
			customerHandler.Create,
		)
		customers.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), customerHandler.List)
		customers.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), customerHandler.Get)
		customers.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), customerHandler.Update)
		customers.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), customerHandler.Delete)
	}

	products := protected.Group("/products")
	{
		products.POST("",
			middleware.RequireRole(middleware.RoleOwner),
			middleware.SubscriptionGuard(db, "products"),
			middleware.LimitGuard(db, "products"),
			productHandler.Create,
		)
		products.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), productHandler.List)
		products.GET("/scan", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), productHandler.Scan)
		products.GET("/inventory", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), productHandler.Inventory)
		products.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), productHandler.Get)
		products.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner), productHandler.Update)
		products.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), productHandler.Delete)
		products.POST("/:id/stock", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), productHandler.AdjustStock)
		products.POST("/:id/image", middleware.RequireRole(middleware.RoleOwner), productHandler.UploadImage)
	}

	sales := protected.Group("/sales")
	{
		sales.POST("",
			middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff),
			middleware.SubscriptionGuard(db, "sales"),
			middleware.LimitGuard(db, "sales"),
			saleHandler.Create,
		)
		sales.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), saleHandler.List)
		// Shortcuts for the quick "Sell" screen (top products, recent customers).
		sales.GET("/shortcuts", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), handlerQuickSale.NewHandler(db).Shortcuts)
		sales.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), saleHandler.Get)
		sales.POST("/:id/receipt", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), saleHandler.GenerateReceipt)
		sales.POST("/:id/payment", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), saleHandler.RecordPayment)
		sales.PATCH("/:id/cancel", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), saleHandler.Cancel)
	}

	invoices := protected.Group("/invoices")
	invoices.Use(middleware.SubscriptionGuard(db, "invoices"))
	{
		invoices.POST("", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.Create)
		invoices.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), invoiceHandler.List)
		invoices.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), invoiceHandler.Get)

		invoices.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.Update)
		invoices.POST("/:id/revise", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.Revise)
		invoices.GET("/:id/pdf", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), invoiceHandler.DownloadProtectedPDF)

		invoices.POST("/:id/send", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.Send)
		invoices.POST("/:id/payment", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.RecordPayment)
		invoices.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), invoiceHandler.Cancel)
	}

	expenses := protected.Group("/expenses")
	expenses.Use(middleware.SubscriptionGuard(db, "expense_tracking"))
	{
		expenses.GET("/summary", middleware.RequireRole(middleware.RoleOwner), expenseHandler.MonthlySummary)
		expenses.POST("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), expenseHandler.Create)
		expenses.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), expenseHandler.List)
		expenses.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), expenseHandler.Get)
		expenses.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner), expenseHandler.Update)
		expenses.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), expenseHandler.Delete)
	}

	debts := protected.Group("/debts")
	debts.Use(middleware.SubscriptionGuard(db, "debt_tracking"))
	{
		debts.POST("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), debtHandler.Create)
		debts.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), debtHandler.List)
		debts.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), debtHandler.Get)
		debts.POST("/:id/payment", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), debtHandler.RecordPayment)
	}

	recruit := protected.Group("")
	recruit.Use(middleware.SubscriptionGuard(db, "recruitment"))
	{
		jobs := recruit.Group("/jobs")
		jobs.POST("", middleware.RequireRole(middleware.RoleOwner), recruitmentHandler.CreateJob)
		jobs.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), recruitmentHandler.ListJobs)
		jobs.GET("/:id", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), recruitmentHandler.GetJob)
		jobs.PATCH("/:id/close", middleware.RequireRole(middleware.RoleOwner), recruitmentHandler.CloseJob)

		apps := recruit.Group("/applications")
		apps.GET("", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), recruitmentHandler.ListApplications)
		apps.PATCH("/:id/review", middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff), recruitmentHandler.ReviewApplication)
	}

	dp := protected.Group("/digital-products")
	{
		dp.GET("/orders", middleware.RequireRole(middleware.RoleOwner), digitalHandler.ListOrders)
		dp.GET("/orders/:id", middleware.RequireRole(middleware.RoleOwner), digitalHandler.GetOrder)
		dp.POST("/orders/:id/resend-access", middleware.RequireRole(middleware.RoleOwner), digitalHandler.ResendAccess)

		dp.POST("", middleware.RequireRole(middleware.RoleOwner), digitalHandler.Create)
		dp.GET("", middleware.RequireRole(middleware.RoleOwner), digitalHandler.List)
		dp.GET("/:id", middleware.RequireRole(middleware.RoleOwner), digitalHandler.Get)
		dp.PATCH("/:id", middleware.RequireRole(middleware.RoleOwner), digitalHandler.Update)
		dp.DELETE("/:id", middleware.RequireRole(middleware.RoleOwner), digitalHandler.Delete)
		dp.POST("/:id/file", middleware.RequireRole(middleware.RoleOwner), digitalHandler.UploadFile)
		dp.POST("/:id/cover", middleware.RequireRole(middleware.RoleOwner), digitalHandler.UploadCover)
		dp.POST("/:id/gallery", middleware.RequireRole(middleware.RoleOwner), digitalHandler.AddGalleryImage)
		dp.DELETE("/:id/gallery/:index", middleware.RequireRole(middleware.RoleOwner), digitalHandler.RemoveGalleryImage)
	}

	payout := protected.Group("/payout")
	payout.Use(middleware.RequireRole(middleware.RoleOwner))
	{
		payout.GET("/banks", payoutHandler.ListBanks)
		payout.POST("/resolve", payoutHandler.ResolveAccount)
		payout.POST("/verify/start", payoutHandler.StartVerification)
		payout.POST("/verify/resend", payoutHandler.ResendVerification)
		payout.POST("/verify/confirm", payoutHandler.ConfirmVerification)
		payout.GET("/account", payoutHandler.GetDefaultAccount)
		payout.GET("/verify/pending", payoutHandler.GetPendingVerification)
	}

	subs := protected.Group("/subscriptions")
	{
		subs.GET("/me", subscriptionHandler.Get)
		subs.GET("/entitlements", entitlementHandler.Mine)
		subs.POST("/validate-coupon", subscriptionHandler.ValidateCoupon)
		subs.POST("/initiate", subscriptionHandler.Initiate)
		subs.POST("/verify", subscriptionHandler.Verify)
	}

	// Weekly and monthly business summaries: owner only (they show the
	// business's finances), on every package that includes them.
	reportsHandler := handlerReports.NewHandler(db)
	reportsGroup := protected.Group("/reports",
		middleware.RequireRole(middleware.RoleOwner),
		middleware.RequireFeature(db, entitlement.BusinessReports))
	{
		reportsGroup.GET("", reportsHandler.List)
		reportsGroup.GET("/latest-unseen", reportsHandler.LatestUnseen)
		reportsGroup.GET("/:id", reportsHandler.Get)
		reportsGroup.POST("/:id/seen", reportsHandler.MarkSeen)
	}

	// Staff attendance. Everyone checks themselves in and out; only the owner
	// sees the whole team, sets working hours and corrects records.
	attendanceHandler := handlerAttendance.NewHandler(db)
	ownerOnly := middleware.RequireRole(middleware.RoleOwner)
	attendanceGroup := protected.Group("/attendance",
		middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff),
		middleware.RequireFeature(db, entitlement.Attendance))
	{
		attendanceGroup.GET("/today", attendanceHandler.Today)
		attendanceGroup.POST("/check-in", attendanceHandler.CheckIn)
		attendanceGroup.POST("/check-out", attendanceHandler.CheckOut)
		attendanceGroup.GET("/records", attendanceHandler.List)
		attendanceGroup.GET("/settings", attendanceHandler.GetSettings)
		attendanceGroup.PUT("/settings", ownerOnly, attendanceHandler.PutSettings)
		attendanceGroup.GET("/summary", ownerOnly, attendanceHandler.Summary)
		attendanceGroup.POST("/records", ownerOnly, attendanceHandler.Create)
		attendanceGroup.PATCH("/records/:id", ownerOnly, attendanceHandler.Amend)
		attendanceGroup.GET("/records/:id/amendments", ownerOnly, attendanceHandler.Amendments)
	}

	// Event tickets (Pro and Premium). The owner creates and manages events;
	// staff can see sales and check tickets in at the door.
	eventsGroup := protected.Group("/events",
		middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff),
		middleware.RequireFeature(db, entitlement.EventTickets))
	{
		eventsGroup.GET("", eventsHandler.List)
		eventsGroup.POST("", ownerOnly, eventsHandler.Create)
		eventsGroup.GET("/:id", eventsHandler.Get)
		eventsGroup.PATCH("/:id", ownerOnly, eventsHandler.Update)
		eventsGroup.POST("/:id/ticket-types", ownerOnly, eventsHandler.AddType)
		eventsGroup.PATCH("/:id/ticket-types/:tid", ownerOnly, eventsHandler.UpdateType)
		eventsGroup.GET("/:id/orders", eventsHandler.Orders)
		eventsGroup.POST("/:id/check-in", eventsHandler.CheckIn)
	}

	// Monthly customer fees: agreements, one bill per month, payments and
	// reminders. Owner and staff can record payments; only the owner sets up,
	// changes or cancels agreements and reverses payments.
	feesHandler := handlerFees.NewHandler(db)
	feesGroup := protected.Group("/fees",
		middleware.RequireRole(middleware.RoleOwner, middleware.RoleStaff),
		middleware.RequireFeature(db, entitlement.RecurringFees))
	{
		feesGroup.GET("/agreements", feesHandler.ListAgreements)
		feesGroup.POST("/agreements", ownerOnly, feesHandler.CreateAgreement)
		feesGroup.GET("/agreements/:id", feesHandler.GetAgreement)
		feesGroup.PATCH("/agreements/:id", ownerOnly, feesHandler.UpdateAgreement)
		feesGroup.GET("/bills", feesHandler.ListBills)
		feesGroup.GET("/bills/:id", feesHandler.GetBill)
		feesGroup.POST("/bills/:id/payments", feesHandler.RecordPayment)
		feesGroup.POST("/payments/:id/reverse", ownerOnly, feesHandler.ReversePayment)
		feesGroup.GET("/summary", feesHandler.Summary)
	}

	adminAuthGroup := v1.Group("/admin/auth")
	adminAuthGroup.Use(middleware.SharedLimit(db, "admin-auth", 10, time.Minute))
	{
		adminAuthGroup.POST("/login",
			middleware.AdminLoginRateLimiter(redisClient),
			adminAuthHandler.Login,
		)
		adminAuthGroup.POST("/verify-otp",
			middleware.AdminVerifyOTPRateLimiter(redisClient),
			adminAuthHandler.VerifyOTP,
		)
		adminAuthGroup.POST("/resend-otp",
			middleware.AdminResendOTPRateLimiter(redisClient),
			adminAuthHandler.ResendOTP,
		)
		adminAuthGroup.POST("/setup-password", adminAuthHandler.SetupPassword)
		adminAuthGroup.POST("/refresh", adminAuthHandler.Refresh)
		adminAuthGroup.POST("/logout", adminAuthHandler.Logout)
	}

	admin := v1.Group("/admin")
	admin.Use(middleware.AdminAuthMiddleware(adminSecret), middleware.ActiveAccount(db, true), middleware.SharedLimit(db, "admin", 120, time.Minute), middleware.DurableWrites(db))
	platform.Register(db, protected, admin)
	{
		admin.GET("/me", adminAuthHandler.WhoAmI)
		// Recent failures, recurring problems and third-party outages for this
		// API instance. Codes, routes and request IDs only; no customer data.
		admin.GET("/system/errors",
			middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin),
			middleware.ErrorReport,
		)
		admin.GET("/dashboard", func(c *gin.Context) {
			c.JSON(200, gin.H{"success": true, "message": "welcome to the admin dashboard"})
		})

		analytics := admin.Group("/analytics")
		{
			analytics.GET("/overview",
				middleware.RequireAdminRole(
					middleware.AdminRoleSuperAdmin,
					middleware.AdminRoleSupport,
					middleware.AdminRoleFinance,
				),
				placeholderOK,
			)
			analytics.GET("/businesses",
				middleware.RequireAdminRole(
					middleware.AdminRoleSuperAdmin,
					middleware.AdminRoleSupport,
				),
				placeholderOK,
			)
			analytics.GET("/revenue",
				middleware.RequireAdminRole(
					middleware.AdminRoleSuperAdmin,
					middleware.AdminRoleFinance,
				),
				placeholderOK,
			)
		}

		admins := admin.Group("/admins")
		admins.Use(middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin))
		{
			admins.POST("/invite", adminAuthHandler.InviteAdmin)
			admins.GET("", adminAuthHandler.ListAdmins)
			admins.GET("/:id", adminAuthHandler.GetAdmin)
			admins.PATCH("/:id", adminAuthHandler.UpdateAdmin)
			admins.DELETE("/:id", adminAuthHandler.DeactivateAdmin)
		}

		settings := admin.Group("/settings")
		settings.Use(middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin))
		{
			settings.GET("", placeholderOK)
			settings.PATCH("", placeholderOK)
		}

		// Package and feature configuration. Changes are super-admin only and
		// recorded in the subscription change history.
		catalog := admin.Group("/catalog")
		{
			readers := middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport, middleware.AdminRoleFinance)
			catalog.GET("", readers, entitlementHandler.Catalog)
			catalog.GET("/history", readers, entitlementHandler.CatalogHistory)
			catalog.PATCH("/features/:key", middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin), entitlementHandler.UpdateFeature)
			catalog.PATCH("/plans/:code", middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin), entitlementHandler.UpdatePlan)
			catalog.PUT("/plans/:code/entitlements", middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin), entitlementHandler.SetPlanEntitlements)
		}

		coupons := admin.Group("/coupons")
		{
			coupons.POST("",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin),
				couponHandler.Create,
			)
			coupons.GET("",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport),
				couponHandler.List,
			)
			coupons.GET("/:id",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport),
				couponHandler.Get,
			)
			coupons.PATCH("/:id",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin),
				couponHandler.Update,
			)
			coupons.DELETE("/:id",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin),
				couponHandler.Delete,
			)
		}

		businesses := admin.Group("/businesses")
		{
			businesses.GET("/:id/entitlements",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport, middleware.AdminRoleFinance),
				entitlementHandler.Business)
			businesses.GET("/:id/subscription-history",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport, middleware.AdminRoleFinance),
				entitlementHandler.BusinessHistory)
			businesses.PUT("/:id/custom-subscription",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleFinance),
				entitlementHandler.ConfigureCustom)
			businesses.PATCH("/:id/features/:key",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin),
				entitlementHandler.SetFeatureState)

			businesses.GET("",
				middleware.RequireAdminRole(
					middleware.AdminRoleSuperAdmin,
					middleware.AdminRoleSupport,
					middleware.AdminRoleFinance,
				),
				adminBusinessHandler.List,
			)
			businesses.GET("/:id",
				middleware.RequireAdminRole(
					middleware.AdminRoleSuperAdmin,
					middleware.AdminRoleSupport,
					middleware.AdminRoleFinance,
				),
				adminBusinessHandler.Get,
			)
			businesses.PATCH("/:id/verify",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleSupport),
				adminBusinessHandler.SetVerified,
			)
			businesses.POST("/:id/subscription/comp",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleFinance),
				adminBusinessHandler.CompSubscription,
			)
			businesses.POST("/:id/subscription/extend",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleFinance),
				adminBusinessHandler.ExtendSubscription,
			)
			businesses.POST("/:id/subscription/cancel",
				middleware.RequireAdminRole(middleware.AdminRoleSuperAdmin, middleware.AdminRoleFinance),
				adminBusinessHandler.CancelSubscription,
			)
		}
	}
}

func placeholderOK(c *gin.Context) {
	c.JSON(501, gin.H{"success": false, "message": "not yet implemented"})
}
