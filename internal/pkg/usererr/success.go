package usererr

// Success messages, keyed by "METHOD route-pattern" (gin's FullPath).
//
// The response middleware sets "message" on successful JSON responses for
// these routes so the wording is identical everywhere in the app. Read-only
// requests (GET) are deliberately absent: loading a page needs no toast.
var successMessages = map[string]string{
	// Account
	"POST /api/v1/auth/register":            "Your account has been created. Check your email to verify your account.",
	"POST /api/v1/auth/logout":              "You have been signed out.",
	"POST /api/v1/auth/verify":              "Your email address has been verified.",
	"POST /api/v1/auth/resend-verification": "We have sent you a new verification email.",
	"POST /api/v1/auth/forgot-password":     "If an account exists for this email, we have sent instructions to reset your password.",
	"POST /api/v1/auth/reset-password":      "Your password has been reset. You can now sign in.",

	// Business profile
	"PATCH /api/v1/business/me":                  "Changes saved successfully.",
	"POST /api/v1/business/me/logo":              "Business logo updated successfully.",
	"PATCH /api/v1/business/me/visibility":       "Visibility settings updated successfully.",
	"POST /api/v1/business/me/gallery":           "Image added to your gallery.",
	"DELETE /api/v1/business/me/gallery/:index":  "Image removed from your gallery.",
	"PATCH /api/v1/business/me/storefront-video": "Storefront video updated successfully.",
	"PUT /api/v1/business/me/keywords":           "Business keywords updated successfully.",

	// Staff
	"POST /api/v1/staff":       "Staff member added successfully.",
	"DELETE /api/v1/staff/:id": "Staff member deactivated successfully.",

	// Stores
	"POST /api/v1/stores":              "Store created successfully.",
	"PATCH /api/v1/stores/:id":         "Store updated successfully.",
	"PATCH /api/v1/stores/:id/default": "Main store updated successfully.",
	"DELETE /api/v1/stores/:id":        "Store deleted successfully.",

	// Customers
	"POST /api/v1/customers":       "Customer added successfully.",
	"PATCH /api/v1/customers/:id":  "Customer details updated successfully.",
	"DELETE /api/v1/customers/:id": "Customer removed successfully.",

	// Products and inventory
	"POST /api/v1/products":           "Product added to inventory.",
	"PATCH /api/v1/products/:id":      "Product updated successfully.",
	"DELETE /api/v1/products/:id":     "Product removed successfully.",
	"POST /api/v1/products/:id/stock": "Stock level updated successfully.",
	"POST /api/v1/products/:id/image": "Product image updated successfully.",

	// Sales
	"POST /api/v1/sales":             "Sale recorded successfully.",
	"POST /api/v1/sales/:id/receipt": "Receipt sent successfully.",
	"POST /api/v1/sales/:id/payment": "Payment recorded successfully.",
	"PATCH /api/v1/sales/:id/cancel": "Sale cancelled successfully.",

	// Invoices
	"POST /api/v1/invoices":             "Invoice created successfully.",
	"PATCH /api/v1/invoices/:id":        "Invoice updated successfully.",
	"POST /api/v1/invoices/:id/revise":  "Invoice revision created successfully.",
	"POST /api/v1/invoices/:id/send":    "Invoice sent successfully.",
	"POST /api/v1/invoices/:id/payment": "Payment recorded successfully.",
	"DELETE /api/v1/invoices/:id":       "Invoice cancelled successfully.",

	// Expenses
	"POST /api/v1/expenses":       "Expense recorded successfully.",
	"PATCH /api/v1/expenses/:id":  "Expense updated successfully.",
	"DELETE /api/v1/expenses/:id": "Expense removed successfully.",

	// Debts
	"POST /api/v1/debts":             "Debt recorded successfully.",
	"POST /api/v1/debts/:id/payment": "Debt payment recorded successfully.",

	// Recruitment
	"POST /api/v1/jobs":                             "Job opening published successfully.",
	"PATCH /api/v1/jobs/:id/close":                  "Job opening closed successfully.",
	"PATCH /api/v1/applications/:id/review":         "Application review saved successfully.",
	"POST /api/v1/public/jobs/:id/apply":            "Your application has been submitted successfully.",
	"POST /api/v1/public/assessment/:app_id/submit": "Your assessment has been submitted successfully.",

	// Digital store
	"POST /api/v1/digital-products":                          "Digital product created successfully.",
	"PATCH /api/v1/digital-products/:id":                     "Digital product updated successfully.",
	"DELETE /api/v1/digital-products/:id":                    "Digital product removed successfully.",
	"POST /api/v1/digital-products/:id/file":                 "File uploaded successfully.",
	"POST /api/v1/digital-products/:id/cover":                "Cover image updated successfully.",
	"POST /api/v1/digital-products/:id/gallery":              "Image added to the gallery.",
	"DELETE /api/v1/digital-products/:id/gallery/:index":     "Image removed from the gallery.",
	"POST /api/v1/digital-products/orders/:id/resend-access": "Access details have been sent to the customer again.",

	// Payout account
	"POST /api/v1/payout/verify/start":   "We have sent you a verification code.",
	"POST /api/v1/payout/verify/resend":  "We have sent you a new verification code.",
	"POST /api/v1/payout/verify/confirm": "Payout account verified successfully.",

	// Subscriptions
	"POST /api/v1/subscriptions/verify":          "Subscription updated successfully.",
	"POST /api/v1/subscriptions/validate-coupon": "Coupon applied successfully.",

	// Administration
	"POST /api/v1/admin/auth/setup-password":                "Your password has been set. You can now sign in.",
	"POST /api/v1/admin/auth/resend-otp":                    "We have sent you a new verification code.",
	"POST /api/v1/admin/admins/invite":                      "Invitation sent successfully.",
	"PATCH /api/v1/admin/admins/:id":                        "Team member updated successfully.",
	"DELETE /api/v1/admin/admins/:id":                       "Team member deactivated successfully.",
	"POST /api/v1/admin/coupons":                            "Coupon created successfully.",
	"PATCH /api/v1/admin/coupons/:id":                       "Coupon updated successfully.",
	"DELETE /api/v1/admin/coupons/:id":                      "Coupon removed successfully.",
	"POST /api/v1/admin/businesses/:id/subscription/comp":   "Package granted successfully.",
	"POST /api/v1/admin/businesses/:id/subscription/extend": "Subscription extended successfully.",
	"POST /api/v1/admin/businesses/:id/subscription/cancel": "Subscription cancelled successfully.",
}

// SuccessMessage returns the standard success message for a route, if any.
func SuccessMessage(method, route string) (string, bool) {
	m, ok := successMessages[method+" "+route]
	return m, ok
}
