package geo

interface Shape {
    fun area(): Double
}

class Circle : Shape {
    override fun area(): Double = 3.14
}

class Square : Shape {
    override fun area(): Double = 1.0
}

object Report {
    fun total(a: Shape, b: Shape): Double = a.area() + b.area()
    fun helper(): Int = 1
}
