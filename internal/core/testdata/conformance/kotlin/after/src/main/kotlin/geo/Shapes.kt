package geo

interface Shape {
    fun area(scale: Double): Double
}

class Circle : Shape {
    override fun area(scale: Double): Double = 3.14 * scale
}

class Square : Shape {
    override fun area(): Double = 1.0
}

object Report {
    fun total(a: Shape, b: Shape): Double = a.area() + b.area()
}
