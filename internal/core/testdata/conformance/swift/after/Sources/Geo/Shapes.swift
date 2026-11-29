public protocol Shape {
    func area(scale: Double) -> Double
}

public struct Circle: Shape {
    public init() {}
    public func area(scale: Double) -> Double { return 3.14 * scale }
}

public struct Square: Shape {
    public init() {}
    public func area() -> Double { return 1.0 }
}

public func total(_ a: Shape, _ b: Shape) -> Double { return a.area() + b.area() }

