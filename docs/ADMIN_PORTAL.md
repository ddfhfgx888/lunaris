# Enterprise Internal Portal & First-Install Guide

Lunaris strictly separates the **User-Facing AI Service** from the **Enterprise Internal Management & Customer Support System**. Regular end-users never see admin or support-desk buttons inside their AI workspace.

---

## 1. Dual-System Entry Points

| System | Entry URL | Audience |
| --- | --- | --- |
| **User-Facing AI Service** | `https://<your-domain>/app/` | End users (Chat, Artifacts, Projects, Code, Teams, Live Voice/Live2D, Subscriptions) |
| **Enterprise Internal Portal** | `https://<your-domain>/app/admin` (alias: `/admin`, `/staff`) | Platform Admins, Operations Staff (`ops`), and Support Agents |
| **Direct Support Desk Entry** | `https://<your-domain>/app/support-desk` (alias: `/support-desk`) | Opens the same Enterprise Internal Portal directly on the Support Desk tab |

> **Security Isolation**: Regular consumer accounts (`platform_role = ''`) are rejected by `/api/v1/portal/auth/login` and cannot access `/app/admin` or `/app/support-desk`. Consumer UI (`/app/`) contains zero links to the Admin Console or Support Desk.

---

## 2. Unified Enterprise Account System (Admin + Ops + Support)

All internal staff share a single authentication portal (`/app/admin`):

- **Platform Administrator (`admin`)**: Signs in with their administrator email, password, and optional 2FA TOTP code. One login automatically provisions a full-permission Support Desk session as well—enabling one-click switching between **Admin Console** and **Support Desk** in the top portal bar.
- **Operations Staff (`ops`)**: Signs in with their assigned ops email/password to access the scoped **Ops Panel** (only the sections granted by the platform administrator).
- **Support Agent (`support`)**: Created by the administrator under **Admin Console → Support & Tickets → Agents** with granular permissions (`ticket:reply`, `user:reset_limits`, `user:adjust_credits`, etc.). Signs in with their agent username and password at `/app/admin` or `/app/support-desk` and lands directly in the **Support Desk**.

---

## 3. First-Install Setup Flow

On a fresh installation (before any administrator account exists, or before PostgreSQL is configured):

1. Open `https://<your-domain>/` or `https://<your-domain>/app/` — Lunaris automatically displays the **First-Install Setup Wizard** as the very first screen.
2. Copy the one-time `setupToken` printed in the backend startup logs (`docker compose logs backend`).
3. Complete the guided steps:
   - **Database** *(only when `LUNARIS_DATABASE_URL` is not yet configured)*
   - **Administrator Account** (email & password)
   - **Site Branding & Registration Policy** (product name, domain, logo, favicon, accent color, open/closed/invite/approval registration)
   - **Billing Toggle** (optional — disable for pure internal/team deployment, or enable with currency & default plan)
4. Upon completion, the wizard displays your standalone **Enterprise Internal Portal URL** (`https://<your-domain>/app/admin`) and routes you straight into the Admin Portal to add your first LLM provider channel and models.
