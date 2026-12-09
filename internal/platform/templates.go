package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/pkg/email"
)

// ─── Placeholders ────────────────────────────────────────────────────────────

// Placeholders lists what admins can type in a subject, label, message or
// button. Each is filled in for every person who receives the message.
var Placeholders = []struct{ Key, Meaning string }{
	{"first_name", "Person's first name"},
	{"last_name", "Person's last name"},
	{"business_name", "Business name"},
	{"plan", "Current package"},
	{"plan_price", "Package price a month"},
	{"period_end", "Date the current plan ends or ended"},
	{"grace_end", "Last day of grace, when the plan has ended"},
}

// profile is a recipient with the details used to fill placeholders.
type profile struct {
	ID           uuid.UUID  `json:"id"`
	Email        string     `json:"email"`
	FirstName    string     `json:"first_name"`
	LastName     string     `json:"last_name"`
	BusinessName string     `json:"business_name,omitempty"`
	PlanName     string     `json:"plan,omitempty"`
	PlanPrice    int64      `json:"plan_price,omitempty"`
	PeriodEnd    *time.Time `json:"period_end,omitempty"`
	GraceEnd     *time.Time `json:"grace_end,omitempty"`
}

var lagos = time.FixedZone("Africa/Lagos", 3600)

func naira(kobo int64) string {
	n := kobo / 100
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	if k := kobo % 100; k != 0 {
		return fmt.Sprintf("₦%s.%02d", out, k)
	}
	return "₦" + string(out)
}

func (p profile) values() map[string]string {
	or := func(v, fallback string) string {
		if strings.TrimSpace(v) == "" {
			return fallback
		}
		return strings.TrimSpace(v)
	}
	date := func(t *time.Time, fallback string) string {
		if t == nil {
			return fallback
		}
		return t.In(lagos).Format("2 January 2006")
	}
	price := "free"
	if p.PlanPrice > 0 {
		price = naira(p.PlanPrice)
	}
	return map[string]string{
		"first_name":    or(p.FirstName, "there"),
		"last_name":     strings.TrimSpace(p.LastName),
		"business_name": or(p.BusinessName, "your business"),
		"plan":          or(p.PlanName, "OgaOS"),
		"plan_price":    price,
		"period_end":    date(p.PeriodEnd, "the end of your plan"),
		"grace_end":     date(p.GraceEnd, date(p.PeriodEnd, "the end of your grace days")),
	}
}

func (p profile) replacer() *strings.Replacer {
	var pairs []string
	for k, v := range p.values() {
		pairs = append(pairs, "{{"+k+"}}", v, "{{ "+k+" }}", v)
	}
	return strings.NewReplacer(pairs...)
}

func fillDocument(d Document, r *strings.Replacer) Document {
	out := make(Document, len(d))
	for i, b := range d {
		runs := make([]Run, len(b.Runs))
		for j, run := range b.Runs {
			run.Text = r.Replace(run.Text)
			runs[j] = run
		}
		out[i] = Block{Kind: b.Kind, Runs: runs}
	}
	return out
}

// ─── Profiles and audiences ──────────────────────────────────────────────────

// A person's details come from their main business: the one they own, or
// failing that the first they joined.
const profileFrom = `FROM users u
LEFT JOIN LATERAL (SELECT bu.business_id, bu.role FROM business_users bu
  WHERE bu.user_id=u.id AND bu.is_active=true
  ORDER BY (bu.role='owner') DESC, bu.created_at LIMIT 1) x ON true
LEFT JOIN businesses b ON b.id=x.business_id
LEFT JOIN subscriptions s ON s.business_id=b.id
LEFT JOIN plans p ON p.code=s.plan`

const profileSelect = `SELECT u.id, u.email, u.first_name, u.last_name,
  COALESCE(b.name,'') AS business_name,
  COALESCE(p.name, s.plan, '') AS plan_name,
  COALESCE(p.monthly_price,0) AS plan_price,
  s.current_period_end AS period_end,
  s.grace_period_ends_at AS grace_end `

// Audiences admins can send to. "selected" means people picked by name.
var audiences = map[string]string{
	"selected": "",
	"all":      "",
	"owners":   "x.role='owner'",
	"expiring": "x.role='owner' AND s.plan<>'free' AND s.status='active' AND s.current_period_end BETWEEN now() AND now()+interval '7 days'",
	"grace":    "x.role='owner' AND s.status='grace_period'",
	"expired":  "x.role='owner' AND s.status='expired'",
	"free":     "x.role='owner' AND COALESCE(s.plan,'free')='free'",
}

func validAudience(a string) bool {
	if _, ok := audiences[a]; ok {
		return true
	}
	code, ok := strings.CutPrefix(a, "plan:")
	return ok && code != "" && len(code) <= 20 && strings.Trim(code, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

func profilesFor(db *gorm.DB, audience string, ids []uuid.UUID) ([]profile, error) {
	where := "u.is_active=true"
	var args []any
	switch {
	case audience == "selected":
		if len(ids) == 0 || len(ids) > 1000 {
			return nil, errors.New("Select 1 to 1000 users")
		}
		where += " AND u.id IN ?"
		args = append(args, ids)
	case strings.HasPrefix(audience, "plan:"):
		where += " AND x.role='owner' AND s.plan=? AND s.status IN ('active','grace_period')"
		args = append(args, strings.TrimPrefix(audience, "plan:"))
	case audiences[audience] != "":
		where += " AND " + audiences[audience]
	}
	var out []profile
	err := db.Raw(profileSelect+profileFrom+" WHERE "+where+" ORDER BY u.id LIMIT 10001", args...).Scan(&out).Error
	if len(out) > 10000 {
		return nil, errors.New("Audience exceeds 10000; select a smaller group")
	}
	return out, err
}

func profileOf(db *gorm.DB, id uuid.UUID) (profile, error) {
	var p profile
	err := db.Raw(profileSelect+profileFrom+" WHERE u.id=?", id).Scan(&p).Error
	return p, err
}

// ─── Buttons and email bodies ────────────────────────────────────────────────

// buttonLink turns a template's link into a full address. A link starting
// with "/" is a page on the OgaOS site.
func buttonLink(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return email.SiteURL(raw), nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", errors.New("Button links must start with https:// or with / for an OgaOS page")
	}
	return raw, nil
}

type content struct {
	Label       string   `json:"label"`
	Subject     string   `json:"subject"`
	Document    Document `json:"document"`
	ButtonLabel string   `json:"button_label"`
	ButtonURL   string   `json:"button_url"`
	Sender      string   `json:"sender"`
}

func (c *content) check() error {
	c.Subject = strings.TrimSpace(c.Subject)
	c.Label = strings.TrimSpace(c.Label)
	c.ButtonLabel = strings.TrimSpace(c.ButtonLabel)
	c.ButtonURL = strings.TrimSpace(c.ButtonURL)
	if c.Sender == "" {
		c.Sender = string(email.Support)
	}
	switch {
	case c.Subject == "" || len(c.Subject) > 160:
		return errors.New("Subject must contain 1 to 160 bytes")
	case len(c.Label) > 40:
		return errors.New("Keep the label to 40 characters")
	case len(c.ButtonLabel) > 40:
		return errors.New("Keep the button text to 40 characters")
	case (c.ButtonLabel == "") != (c.ButtonURL == ""):
		return errors.New("Give the button both its text and its link, or leave both empty")
	case !email.ValidSender(c.Sender):
		return errors.New("Choose who the email comes from")
	}
	if _, err := buttonLink(c.ButtonURL); err != nil {
		return err
	}
	_, err := Render(c.Document)
	return err
}

// personal is the content filled in for one person.
type personal struct {
	Subject, Label, ButtonLabel, ButtonURL string
	Document                               Document
}

func (c content) forPerson(p profile) personal {
	r := p.replacer()
	link, _ := buttonLink(c.ButtonURL)
	return personal{
		Subject:     r.Replace(c.Subject),
		Label:       r.Replace(c.Label),
		ButtonLabel: r.Replace(c.ButtonLabel),
		ButtonURL:   link,
		Document:    fillDocument(c.Document, r),
	}
}

// emailBody is the inside of the email; the layout adds the header and footer.
func (p personal) emailBody() (string, error) {
	inner, err := Render(p.Document)
	if err != nil {
		return "", err
	}
	return email.Intro(p.Label, p.Subject) + inner + email.Button(p.ButtonLabel, p.ButtonURL), nil
}

// ─── Templates ───────────────────────────────────────────────────────────────

type Template struct {
	ID          uuid.UUID `json:"id"`
	Key         *string   `json:"key"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	Description string    `json:"description"`
	Audience    string    `json:"audience"`
	IsBuiltin   bool      `json:"is_builtin"`
	SortOrder   int       `json:"-"`
	UpdatedAt   time.Time `json:"updated_at"`
	content
}

// templateRow is a database row; the document is decoded separately.
type templateRow struct {
	ID          uuid.UUID
	Key         *string
	Name        string
	Category    string
	Description string
	Audience    string
	IsBuiltin   bool
	SortOrder   int
	UpdatedAt   time.Time
	Label       string
	Subject     string
	Document    string
	ButtonLabel string
	ButtonURL   string
	Sender      string
}

var categories = map[string]bool{"subscriptions": true, "growth": true, "account": true, "announcements": true}

type templateInput struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Audience    string `json:"audience"`
	content
}

func (t *templateInput) check() error {
	t.Name = strings.TrimSpace(t.Name)
	t.Description = strings.TrimSpace(t.Description)
	if t.Audience == "" {
		t.Audience = "selected"
	}
	switch {
	case t.Name == "" || len(t.Name) > 80:
		return errors.New("Name must contain 1 to 80 characters")
	case !categories[t.Category]:
		return errors.New("Choose a category")
	case len(t.Description) > 300:
		return errors.New("Keep the description to 300 characters")
	case !validAudience(t.Audience):
		return errors.New("Choose who this template is for")
	}
	return t.content.check()
}

func loadTemplates(db *gorm.DB, where string, args ...any) ([]Template, error) {
	var rows []templateRow
	q := "SELECT id,key,name,category,description,audience,is_builtin,sort_order,updated_at,label,subject,document::text AS document,button_label,button_url,sender FROM email_templates"
	if where != "" {
		q += " WHERE " + where
	}
	if err := db.Raw(q+" ORDER BY sort_order, name", args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Template, 0, len(rows))
	for _, r := range rows {
		t := Template{ID: r.ID, Key: r.Key, Name: r.Name, Category: r.Category, Description: r.Description,
			Audience: r.Audience, IsBuiltin: r.IsBuiltin, SortOrder: r.SortOrder, UpdatedAt: r.UpdatedAt,
			content: content{Label: r.Label, Subject: r.Subject, ButtonLabel: r.ButtonLabel, ButtonURL: r.ButtonURL, Sender: r.Sender}}
		if err := json.Unmarshal([]byte(r.Document), &t.Document); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// TemplateByKey returns a built-in template, or nil when it is missing.
func TemplateByKey(db *gorm.DB, key string) (*Template, error) {
	rows, err := loadTemplates(db, "key=?", key)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func registerTemplates(db *gorm.DB, admin *gin.RouterGroup) {
	admin.GET("/email-templates", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		rows, err := loadTemplates(db, "")
		if err != nil {
			c.JSON(503, gin.H{"message": "Templates unavailable"})
			return
		}
		var ph []gin.H
		for _, p := range Placeholders {
			ph = append(ph, gin.H{"key": "{{" + p.Key + "}}", "meaning": p.Meaning})
		}
		c.JSON(200, gin.H{"data": rows, "placeholders": ph})
	})
	save := func(c *gin.Context, id *uuid.UUID) {
		if !adminAllowed(c) {
			return
		}
		var in templateInput
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"message": "Invalid request"})
			return
		}
		if err := in.check(); err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		doc := documentJSON(in.Document)
		adminID := c.MustGet("admin_id")
		if id == nil {
			newID := uuid.New()
			if err := db.Exec(`INSERT INTO email_templates(id,name,category,description,sender,audience,label,subject,document,button_label,button_url,updated_by)
				VALUES(?,?,?,?,?,?,?,?,?::jsonb,?,?,?)`, newID, in.Name, in.Category, in.Description, in.Sender, in.Audience, in.Label, in.Subject, doc, in.ButtonLabel, in.ButtonURL, adminID).Error; err != nil {
				c.JSON(503, gin.H{"message": "Template could not be saved"})
				return
			}
			c.JSON(201, gin.H{"data": gin.H{"id": newID}})
			return
		}
		r := db.Exec(`UPDATE email_templates SET name=?,category=?,description=?,sender=?,audience=?,label=?,subject=?,document=?::jsonb,button_label=?,button_url=?,updated_by=?,updated_at=now() WHERE id=?`,
			in.Name, in.Category, in.Description, in.Sender, in.Audience, in.Label, in.Subject, doc, in.ButtonLabel, in.ButtonURL, adminID, *id)
		if r.Error != nil {
			c.JSON(503, gin.H{"message": "Template could not be saved"})
			return
		}
		if r.RowsAffected == 0 {
			c.JSON(404, gin.H{"message": "Template not found"})
			return
		}
		c.JSON(200, gin.H{"data": gin.H{"id": *id}})
	}
	admin.POST("/email-templates", func(c *gin.Context) { save(c, nil) })
	admin.PUT("/email-templates/:id", func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"message": "Invalid ID"})
			return
		}
		save(c, &id)
	})
	admin.DELETE("/email-templates/:id", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"message": "Invalid ID"})
			return
		}
		r := db.Exec("DELETE FROM email_templates WHERE id=? AND is_builtin=false", id)
		if r.Error != nil {
			c.JSON(503, gin.H{"message": "Template could not be deleted"})
			return
		}
		if r.RowsAffected == 0 {
			c.JSON(400, gin.H{"message": "Built-in templates can be edited but not deleted"})
			return
		}
		c.JSON(200, gin.H{"success": true})
	})
}
