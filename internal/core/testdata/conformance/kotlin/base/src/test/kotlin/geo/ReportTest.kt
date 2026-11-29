package geo

import kotlin.test.Test
import kotlin.test.assertTrue

class ReportTest {
    @Test
    fun totalAdds() {
        assertTrue(Report.total(Circle(), Square()) > 0)
        Report.helper()
    }
}
