namespace Geo
{
    public interface IShape { double Area(); }
    public class Circle : IShape { public double Area() { return 3.14; } }
    public class Square : IShape { public double Area() { return 1.0; } }
    public static class Report
    {
        public static double Total(IShape a, IShape b) { return a.Area() + b.Area(); }
        public static int Helper() { return 1; }
    }
}
