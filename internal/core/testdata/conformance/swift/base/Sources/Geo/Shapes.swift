public protocol Shape {
    func area() -> Double
}

public struct Circle: Shape {
    public init() {}
    public func area() -> Double { return 3.14 }
}

public struct Square: Shape {
    public init() {}
    public func area() -> Double { return 1.0 }
}

public func total(_ a: Shape, _ b: Shape) -> Double { return a.area() + b.area() }

public func helper() -> Int { return 1 }
