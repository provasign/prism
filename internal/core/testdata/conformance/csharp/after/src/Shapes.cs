namespace Geo
{
    public interface IShape { double Area(int scale); }
    public class Circle : IShape { public double Area(int scale) { return 3.14 * scale; } }
    public class Square : IShape { public double Area() { return 1.0; } }
    public static class Report
    {
        public static double Total(IShape a, IShape b) { return a.Area() + b.Area(); }
    }
}
