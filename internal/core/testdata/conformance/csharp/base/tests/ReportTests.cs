using Xunit;
namespace Geo.Tests
{
    public class ReportTests
    {
        [Fact]
        public void TotalAdds() { Assert.True(Report.Total(new Circle(), new Square()) > 0); Report.Helper(); }
    }
}
