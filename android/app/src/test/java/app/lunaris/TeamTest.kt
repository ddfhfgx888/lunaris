package app.lunaris

import app.lunaris.net.ApiException
import app.lunaris.net.ChatDetail
import app.lunaris.net.KbDoc
import app.lunaris.net.OrgInfo
import app.lunaris.net.PatchOrgMemberReq
import app.lunaris.net.SpacePlan
import app.lunaris.net.TeamHome
import app.lunaris.net.teamPlanUrl
import app.lunaris.ui.screens.isTeamLocked
import app.lunaris.ui.screens.planBadge
import app.lunaris.ui.screens.roleLabel
import app.lunaris.ui.screens.sizeText
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TeamTest {
    private val json = Json { ignoreUnknownKeys = true; explicitNulls = false; encodeDefaults = true; coerceInputValues = true }

    @Test
    fun purchaseOpensTheWebPageForThisTeam() {
        assertEquals("https://chat.example.com/?view=team-plan&team=ab-12", teamPlanUrl("https://chat.example.com/", "ab-12"))
    }

    @Test
    fun badgeShowsPlanTrialOrNoPlan() {
        assertEquals("Team", planBadge(SpacePlan("Team"), true))
        assertEquals("Team 试用", planBadge(SpacePlan("Team", trial = true), true))
        assertEquals("未开通", planBadge(SpacePlan(locked = true), true))
        assertEquals("", planBadge(SpacePlan("Team"), false)) // 自建服务器没启用计费：不出现套餐
        assertEquals("", planBadge(null, true))
    }

    @Test
    fun customRoleNamesStayAsWritten() {
        assertEquals("成员", roleLabel(""))
        assertEquals("财务 Finance", roleLabel("财务 Finance"))
        assertEquals("Analytics viewer", app.lunaris.i18n.I18n.en["数据查看者"])
        assertEquals("Member", app.lunaris.i18n.I18n.en["成员"])
    }

    /** 没有明确确认时，授予所有者的请求必须带 confirm=false，由服务端拒绝。 */
    @Test
    fun ownerGrantNeedsExplicitConfirm() {
        assertTrue(json.encodeToString(PatchOrgMemberReq.serializer(), PatchOrgMemberReq(roleId = "x")).contains("\"confirm\":false"))
    }

    @Test
    fun parsesServerShapes() {
        val o = json.decodeFromString(OrgInfo.serializer(), """{"id":"1","name":"星河","icon":"","type":"team","role":"成员","memberCount":3,"active":true,"plan":{"name":"","endsAt":null,"locked":true}}""")
        assertTrue(o.plan!!.locked)
        val h = json.decodeFromString(
            TeamHome.serializer(),
            """{"id":"1","name":"星河","permissions":["billing:manage"],"billingDisabled":false,"locked":false,"counts":{"members":3,"chats":2},
               "recent":[{"kind":"chat","id":"c","name":"周报","at":"2026-12-24T01:02:03Z","author":"Amy"}],
               "quota":{"limited":true,"windows":{"fiveHour":{"limitAmount":10,"usedAmount":4,"remainingAmount":6,"percent":0.4,"unlimited":false,"exceeded":false,"resetAt":null,"currency":"CNY"},"sevenDay":{"unlimited":true,"percent":0}},
               "seats":5,"members":3,"quotaMode":"shared","extraEnabled":true,"creditUsedMonthAmount":1.5,"creditCapAmount":null},"setup":{"steps":[],"dismissed":false}}""",
        )
        assertEquals(0.4, h.quota.windows.fiveHour.percent, 0.0)
        assertTrue(h.quota.windows.sevenDay.unlimited)
        assertNull(h.quota.creditCapAmount)
        assertNull(h.quota.memberWindows)
        assertEquals("周报", h.recent.single().name)
    }

    /** 旧服务端不返回 mine / team：按本人的个人对话处理，编辑和分享照常可用。 */
    @Test
    fun oldServerChatsStayEditable() {
        val c = json.decodeFromString(ChatDetail.serializer(), """{"id":"1"}""")
        assertTrue(c.mine)
        assertFalse(c.team)
    }

    @Test
    fun smallHelpers() {
        assertTrue(KbDoc("1", status = "processing").working)
        assertFalse(KbDoc("1", status = "error").working)
        assertEquals("1.5 MB", sizeText(1572864))
        assertEquals("2 KB", sizeText(2048))
        assertTrue(ApiException(403, "team.plan_required", "").isTeamLocked())
        assertFalse(ApiException(403, "auth.forbidden", "").isTeamLocked())
    }
}
